// practices: [continuous-delivery, supply-chain-integrity]
package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
)

// findReleaseManifestRoot walks up from the package directory looking for the
// AgentOps repo root, identified by the co-presence of the Go module file and
// the Claude marketplace manifest. Both are tracked, so this works in a fresh clone.
// Returns "" when the test is not running inside a checkout.
func findReleaseManifestRoot(t *testing.T) string {
	t.Helper()
	dir, err := os.Getwd()
	if err != nil {
		t.Fatalf("getwd: %v", err)
	}
	for {
		_, modErr := os.Stat(filepath.Join(dir, "cli", "go.mod"))
		_, pluginErr := os.Stat(filepath.Join(dir, ".claude-plugin", "marketplace.json"))
		if modErr == nil && pluginErr == nil {
			return dir
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return ""
		}
		dir = parent
	}
}

// jsonVersionAt walks a slash-separated path through a decoded JSON document
// and returns the string found there. A numeric element indexes an array
// (e.g. "plugins/0/version").
func jsonVersionAt(doc any, path string) (string, bool) {
	cur := doc
	for _, seg := range strings.Split(path, "/") {
		switch node := cur.(type) {
		case map[string]any:
			next, ok := node[seg]
			if !ok {
				return "", false
			}
			cur = next
		case []any:
			idx, err := strconv.Atoi(seg)
			if err != nil || idx < 0 || idx >= len(node) {
				return "", false
			}
			cur = node[idx]
		default:
			return "", false
		}
	}
	s, ok := cur.(string)
	return s, ok
}

// TestVersion_FallbackMatchesReleaseManifests guards the release-cut invariant
// that every version-bearing release surface agrees with the checked-in
// `version` fallback in main.go.
//
// This closes a real drift class, not a hypothetical one. At the 3.5.0 -> 3.6.0
// cut, `.claude-plugin/plugin.json`, `.claude-plugin/marketplace.json`,
// `.codex-plugin/plugin.json`, and `images/gemini/plugin.json` (since retired) were bumped
// while `images/claude/verify.sh`'s EXPECTED_VERSION default was missed. The
// guard whose whole job is catching plugin.json drift behind the release then
// rejected the CORRECT version, so a user following `images/claude/README.md`
// on the shipped tag would have hit a hard FAIL. The
// `check_manifest_version_consistency` step in `scripts/ci-local-release.sh`
// compares only the two Claude manifests to each other, so it could not see
// this.
//
// ldflags-injected git-describe builds are exempt: they carry a "-g<hash>"
// commit segment or a "-dirty" suffix and are not the checked-in fallback.
func TestVersion_FallbackMatchesReleaseManifests(t *testing.T) {
	if strings.Contains(version, "-g") || strings.HasSuffix(version, "-dirty") {
		t.Skipf("version %q is an ldflags-injected build-describe string, not the checked-in fallback", version)
	}

	root := findReleaseManifestRoot(t)
	if root == "" {
		t.Skip("not running inside an AgentOps checkout; no release manifests to compare")
	}

	jsonSurfaces := map[string][]string{
		filepath.Join("plugin", ".claude-plugin", "plugin.json"): {"version"},
		filepath.Join(".claude-plugin", "marketplace.json"):      {"metadata/version", "plugins/0/version"},
		filepath.Join(".codex-plugin", "plugin.json"):            {"version"},
	}
	for rel, paths := range jsonSurfaces {
		raw, err := os.ReadFile(filepath.Join(root, rel))
		if err != nil {
			t.Errorf("release manifest %s is unreadable: %v", rel, err)
			continue
		}
		var doc any
		if err := json.Unmarshal(raw, &doc); err != nil {
			t.Errorf("release manifest %s is not valid JSON: %v", rel, err)
			continue
		}
		for _, path := range paths {
			got, ok := jsonVersionAt(doc, path)
			if !ok {
				t.Errorf("%s: no string value at JSON path %q", rel, path)
				continue
			}
			if got != version {
				t.Errorf("%s: %s = %q, want %q (main.go release fallback)", rel, path, got, version)
			}
		}
	}

	// images/claude/verify.sh hard-codes the expected release as the default of
	// an env-overridable variable, so it needs a textual read, not a JSON one.
	verifyRel := filepath.Join("images", "claude", "verify.sh")
	raw, err := os.ReadFile(filepath.Join(root, verifyRel))
	if err != nil {
		t.Fatalf("read %s: %v", verifyRel, err)
	}
	expectedVersionRe := regexp.MustCompile(`EXPECTED_VERSION="\$\{AGENTOPS_EXPECTED_VERSION:-([^}"]+)\}"`)
	match := expectedVersionRe.FindSubmatch(raw)
	if match == nil {
		t.Fatalf("%s: no EXPECTED_VERSION default found; the version guard was renamed or removed", verifyRel)
	}
	if got := string(match[1]); got != version {
		t.Errorf("%s: EXPECTED_VERSION default = %q, want %q (main.go release fallback)", verifyRel, got, version)
	}
}

// TestVersion_FallbackHasCuratedReleaseNotes guards the release-cut invariant
// that the checked-in `version` fallback has a curated release-notes file.
//
// `scripts/extract-release-notes.sh` hard-errors without one, and the publisher
// runs it only after the tag is pushed. `tests/docs/validate-doc-release.sh`
// surfaces the sibling CHANGELOG.md requirement before the tag; nothing
// surfaced this one, so a version bump without notes failed only at publish.
// The publisher takes the first match, so a second file for the same version
// makes the published body ambiguous and is rejected too.
func TestVersion_FallbackHasCuratedReleaseNotes(t *testing.T) {
	if strings.Contains(version, "-g") || strings.HasSuffix(version, "-dirty") {
		t.Skipf("version %q is an ldflags-injected build-describe string, not the checked-in fallback", version)
	}

	root := findReleaseManifestRoot(t)
	if root == "" {
		t.Skip("not running inside an AgentOps checkout; no release notes to look for")
	}

	pattern := filepath.Join("docs", "releases", "*-v"+version+"-notes.md")
	matches, err := filepath.Glob(filepath.Join(root, pattern))
	if err != nil {
		t.Fatalf("glob %s: %v", pattern, err)
	}
	if len(matches) != 1 {
		t.Fatalf("found %d curated release-notes files matching %s, want exactly 1: %v", len(matches), pattern, matches)
	}
}

// TestVersion_ReadmeUpgradeSectionLinksCurrentNotes guards the release-cut
// invariant that the README's upgrade section sends readers to the notes for
// the checked-in `version` fallback, and that the linked file exists.
//
// The upgrade section is where an upgrading user starts, and it is edited by
// hand at every cut. Nothing else ties it to the release: the doc gates check
// that links resolve, so a section still pointing at the previous release's
// notes passes them while telling users about the wrong release.
func TestVersion_ReadmeUpgradeSectionLinksCurrentNotes(t *testing.T) {
	if strings.Contains(version, "-g") || strings.HasSuffix(version, "-dirty") {
		t.Skipf("version %q is an ldflags-injected build-describe string, not the checked-in fallback", version)
	}

	root := findReleaseManifestRoot(t)
	if root == "" {
		t.Skip("not running inside an AgentOps checkout; no README to read")
	}

	raw, err := os.ReadFile(filepath.Join(root, "README.md"))
	if err != nil {
		t.Fatalf("read README.md: %v", err)
	}
	notesLinkRe := regexp.MustCompile(`\]\((docs/releases/\d{4}-\d{2}-\d{2}-v` + regexp.QuoteMeta(version) + `-notes\.md)\)`)
	match := notesLinkRe.FindSubmatch(raw)
	if match == nil {
		t.Fatalf("README.md links no docs/releases/<date>-v%s-notes.md; the upgrade section still points at an earlier release", version)
	}
	if _, err := os.Stat(filepath.Join(root, filepath.FromSlash(string(match[1])))); err != nil {
		t.Errorf("README.md links %s, which does not exist: %v", match[1], err)
	}

	parts := strings.SplitN(version, ".", 3)
	if len(parts) < 2 {
		t.Fatalf("version %q is not X.Y.Z", version)
	}
	minor := parts[0] + "." + parts[1]
	if heading := "Upgrading to " + minor + "<"; !strings.Contains(string(raw), heading) {
		t.Errorf("README.md has no %q upgrade heading for version %s", "Upgrading to "+minor, version)
	}
}

// TestReadme_SkillCountMatchesCatalog guards the README's stated skill count
// against the skills directory. The count is written by hand ("The 28 skills
// are a starting point") and went stale across two releases while skills were
// added and removed; no doc gate reads it.
func TestReadme_SkillCountMatchesCatalog(t *testing.T) {
	root := findReleaseManifestRoot(t)
	if root == "" {
		t.Skip("not running inside an AgentOps checkout; no README to read")
	}

	entries, err := os.ReadDir(filepath.Join(root, "skills"))
	if err != nil {
		t.Fatalf("read skills directory: %v", err)
	}
	want := 0
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		if _, err := os.Stat(filepath.Join(root, "skills", entry.Name(), "SKILL.md")); err == nil {
			want++
		}
	}
	if want == 0 {
		t.Fatal("found no skills/<name>/SKILL.md; the count check would pass vacuously")
	}

	raw, err := os.ReadFile(filepath.Join(root, "README.md"))
	if err != nil {
		t.Fatalf("read README.md: %v", err)
	}
	match := regexp.MustCompile(`The (\d+) skills are a starting point`).FindSubmatch(raw)
	if match == nil {
		t.Fatal(`README.md no longer contains "The <N> skills are a starting point"; update this test with the sentence that states the count`)
	}
	got, err := strconv.Atoi(string(match[1]))
	if err != nil {
		t.Fatalf("parse README skill count %q: %v", match[1], err)
	}
	if got != want {
		t.Errorf("README.md says %d skills; skills/ holds %d", got, want)
	}
}

// TestReadme_EvalReportLinksExist guards the README's evidence section: every
// docs/evals/ report it links must be a file in the checkout. The section is
// rewritten by hand when a new measurement replaces an old one, and a renamed
// or unwritten report would ship as a dead link on the front page.
func TestReadme_EvalReportLinksExist(t *testing.T) {
	root := findReleaseManifestRoot(t)
	if root == "" {
		t.Skip("not running inside an AgentOps checkout; no README to read")
	}

	raw, err := os.ReadFile(filepath.Join(root, "README.md"))
	if err != nil {
		t.Fatalf("read README.md: %v", err)
	}
	linkRe := regexp.MustCompile(`\]\((docs/evals/[^)#\s]+\.md)(?:#[^)]*)?\)`)
	matches := linkRe.FindAllSubmatch(raw, -1)
	if len(matches) == 0 {
		t.Fatal("README.md links no docs/evals/ report; the evidence section lost its source")
	}
	for _, match := range matches {
		rel := string(match[1])
		if _, err := os.Stat(filepath.Join(root, filepath.FromSlash(rel))); err != nil {
			t.Errorf("README.md links %s, which does not exist: %v", rel, err)
		}
	}
}

// markdownLinkTargetRe captures the target of a Markdown inline link, without
// an optional title.
var markdownLinkTargetRe = regexp.MustCompile(`\]\(([^)\s]+)[^)]*\)`)

// relativeLinkTargets returns the link targets in text that resolve against the
// file's own location: everything except absolute URLs, mail addresses, in-page
// anchors and the targets named in rewritten.
func relativeLinkTargets(text string, rewritten ...string) []string {
	allowed := make(map[string]bool, len(rewritten))
	for _, target := range rewritten {
		allowed[target] = true
	}
	var relative []string
	for _, match := range markdownLinkTargetRe.FindAllStringSubmatch(text, -1) {
		target := match[1]
		absolute := strings.HasPrefix(target, "https://") || strings.HasPrefix(target, "http://") ||
			strings.HasPrefix(target, "mailto:") || strings.HasPrefix(target, "#")
		if absolute || allowed[target] {
			continue
		}
		relative = append(relative, target)
	}
	return relative
}

// changelogSection returns the "## [version]" section of a Keep a Changelog
// file, up to the next "## [" heading, or "" when the file has no such section.
func changelogSection(changelog, version string) string {
	heading := "## [" + version + "]"
	start := strings.Index("\n"+changelog, "\n"+heading)
	if start < 0 {
		return ""
	}
	section := changelog[start:]
	if end := strings.Index(section, "\n## ["); end >= 0 {
		return section[:end]
	}
	return section
}

func TestRelativeLinkTargets(t *testing.T) {
	cases := []struct {
		name      string
		text      string
		rewritten []string
		want      []string
	}{
		{name: "absolute URL", text: "[notes](https://github.com/boshu2/agentops/blob/main/docs/x.md)"},
		{name: "in-page anchor", text: "[limits](#limits)"},
		{name: "mail address", text: "[mail](mailto:someone@example.com)"},
		{name: "repo-relative path", text: "[ledger](docs/practice-ledger.md)", want: []string{"docs/practice-ledger.md"}},
		{name: "relative path with anchor", text: "[rules](skills/memory/SKILL.md#access)", want: []string{"skills/memory/SKILL.md#access"}},
		{name: "relative path with title", text: `[page](docs/x.md "A page")`, want: []string{"docs/x.md"}},
		{name: "parent changelog without rewrite", text: "[Full changelog](../CHANGELOG.md)", want: []string{"../CHANGELOG.md"}},
		{name: "parent changelog with rewrite", text: "[Full changelog](../CHANGELOG.md)", rewritten: []string{"../CHANGELOG.md"}},
		{
			name: "mixed",
			text: "[a](https://example.com) and [b](docs/b.md), then [c](#c) and [d](../d.md)",
			want: []string{"docs/b.md", "../d.md"},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := relativeLinkTargets(tc.text, tc.rewritten...)
			if strings.Join(got, "\n") != strings.Join(tc.want, "\n") {
				t.Errorf("relativeLinkTargets(%q) = %q, want %q", tc.text, got, tc.want)
			}
		})
	}
}

func TestChangelogSection(t *testing.T) {
	changelog := "# Changelog\n\n## [Unreleased]\n\n## [2.1.0] - 2026-01-02\n\n- new [page](docs/new.md)\n\n## [2.0.0] - 2026-01-01\n\n- old [page](docs/old.md)\n"
	cases := []struct {
		version string
		want    string
	}{
		{version: "2.1.0", want: "## [2.1.0] - 2026-01-02\n\n- new [page](docs/new.md)\n"},
		{version: "2.0.0", want: "## [2.0.0] - 2026-01-01\n\n- old [page](docs/old.md)\n"},
		{version: "9.9.9", want: ""},
		// A version that is only a prefix of a heading must not match it.
		{version: "2.1", want: ""},
	}
	for _, tc := range cases {
		if got := changelogSection(changelog, tc.version); got != tc.want {
			t.Errorf("changelogSection(%q) = %q, want %q", tc.version, got, tc.want)
		}
	}
	if got := changelogSection("## [1.0.0] - 2026-01-01\n\n- first\n", "1.0.0"); got != "## [1.0.0] - 2026-01-01\n\n- first\n" {
		t.Errorf("a section on the first line was not found: got %q", got)
	}
}

// TestVersion_ReleaseBodyUsesAbsoluteLinks guards the two hand-written texts
// that become the GitHub release body for the checked-in `version` fallback:
// the curated notes and the version's CHANGELOG.md section.
//
// A release page is not in the repository tree, so a link written relative to
// the file is dead there. `scripts/extract-release-notes.sh` rewrites only
// `../CHANGELOG.md` and `../../CHANGELOG.md`, and only in the curated notes;
// it embeds the changelog section as written. The doc gates check that links
// resolve from the file, so a relative link passes them and still ships dead.
func TestVersion_ReleaseBodyUsesAbsoluteLinks(t *testing.T) {
	if strings.Contains(version, "-g") || strings.HasSuffix(version, "-dirty") {
		t.Skipf("version %q is an ldflags-injected build-describe string, not the checked-in fallback", version)
	}

	root := findReleaseManifestRoot(t)
	if root == "" {
		t.Skip("not running inside an AgentOps checkout; no release body to read")
	}

	const fix = "use https://github.com/boshu2/agentops/blob/main/<path>"

	pattern := filepath.Join("docs", "releases", "*-v"+version+"-notes.md")
	matches, err := filepath.Glob(filepath.Join(root, pattern))
	if err != nil {
		t.Fatalf("glob %s: %v", pattern, err)
	}
	if len(matches) != 1 {
		t.Fatalf("found %d curated release-notes files matching %s, want exactly 1", len(matches), pattern)
	}
	notes, err := os.ReadFile(matches[0])
	if err != nil {
		t.Fatalf("read %s: %v", matches[0], err)
	}
	if relative := relativeLinkTargets(string(notes), "../CHANGELOG.md", "../../CHANGELOG.md"); len(relative) > 0 {
		t.Errorf("%s has link targets that are dead in the release body: %q; %s", filepath.Base(matches[0]), relative, fix)
	}

	changelog, err := os.ReadFile(filepath.Join(root, "CHANGELOG.md"))
	if err != nil {
		t.Fatalf("read CHANGELOG.md: %v", err)
	}
	section := changelogSection(string(changelog), version)
	if section == "" {
		t.Fatalf("CHANGELOG.md has no \"## [%s]\" section", version)
	}
	if relative := relativeLinkTargets(section); len(relative) > 0 {
		t.Errorf("CHANGELOG.md section [%s] has link targets that are dead in the release body: %q; %s", version, relative, fix)
	}
}

// changelogReleaseDate returns the date in a Keep a Changelog heading
// "## [version] - YYYY-MM-DD", or "" when the file has no such dated heading.
func changelogReleaseDate(changelog, version string) string {
	re := regexp.MustCompile(`(?m)^## \[` + regexp.QuoteMeta(version) + `\] - (\d{4}-\d{2}-\d{2})[ \t]*$`)
	if match := re.FindStringSubmatch(changelog); match != nil {
		return match[1]
	}
	return ""
}

func TestChangelogReleaseDate(t *testing.T) {
	changelog := "# Changelog\n\n## [Unreleased]\n\n## [2.1.0] - 2026-01-02\n\n- new\n\n## [2.0.0] - 2026-01-01\n\n- old\n\n## [1.9.0]\n\n- undated\n"
	cases := []struct {
		version string
		want    string
	}{
		{version: "2.1.0", want: "2026-01-02"},
		{version: "2.0.0", want: "2026-01-01"},
		{version: "9.9.9", want: ""},
		// A version that is only a prefix of a heading must not match it.
		{version: "2.1", want: ""},
		// A heading without a date is not a dated release.
		{version: "1.9.0", want: ""},
		{version: "Unreleased", want: ""},
	}
	for _, tc := range cases {
		if got := changelogReleaseDate(changelog, tc.version); got != tc.want {
			t.Errorf("changelogReleaseDate(%q) = %q, want %q", tc.version, got, tc.want)
		}
	}
}

// TestVersion_NotesFileAndChangelogCarryTheSameDate guards the two hand-written
// dates of the checked-in `version` fallback against each other.
//
// The curated notes carry the release date in their file name and the changelog
// carries it in its heading. A release prepared on one day and tagged on a
// later one is re-dated by hand; changing only one of the two publishes two
// dates for one release, and no doc gate compares them.
func TestVersion_NotesFileAndChangelogCarryTheSameDate(t *testing.T) {
	if strings.Contains(version, "-g") || strings.HasSuffix(version, "-dirty") {
		t.Skipf("version %q is an ldflags-injected build-describe string, not the checked-in fallback", version)
	}

	root := findReleaseManifestRoot(t)
	if root == "" {
		t.Skip("not running inside an AgentOps checkout; no release dates to compare")
	}

	pattern := filepath.Join("docs", "releases", "*-v"+version+"-notes.md")
	matches, err := filepath.Glob(filepath.Join(root, pattern))
	if err != nil {
		t.Fatalf("glob %s: %v", pattern, err)
	}
	if len(matches) != 1 {
		t.Fatalf("found %d curated release-notes files matching %s, want exactly 1", len(matches), pattern)
	}
	name := filepath.Base(matches[0])
	dateMatch := regexp.MustCompile(`^(\d{4}-\d{2}-\d{2})-v`).FindStringSubmatch(name)
	if dateMatch == nil {
		t.Fatalf("%s does not start with a YYYY-MM-DD date", name)
	}
	notesDate := dateMatch[1]

	changelog, err := os.ReadFile(filepath.Join(root, "CHANGELOG.md"))
	if err != nil {
		t.Fatalf("read CHANGELOG.md: %v", err)
	}
	changelogDate := changelogReleaseDate(string(changelog), version)
	if changelogDate == "" {
		t.Fatalf("CHANGELOG.md has no dated \"## [%s] - YYYY-MM-DD\" heading", version)
	}
	if notesDate != changelogDate {
		t.Errorf("release %s is dated %s in %s and %s in CHANGELOG.md; re-date both, and the README link, together", version, notesDate, name, changelogDate)
	}
}
