package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Stegnerd/prstk/internal/plan"
)

// fillEpic writes the EPIC.md sections an epic handoff needs.
func (e *env) fillEpic(slug string) {
	e.t.Helper()
	ep := e.loadEpic(slug)
	if err := ep.SaveBody(func(old string) string {
		old = strings.Replace(old, "## Goal\n\n", "## Goal\n\nShip the big thing.\n\n", 1)
		old = strings.Replace(old, "## Phase split\n\n", "## Phase split\n\nAlpha then beta.\n\n", 1)
		return strings.Replace(old, "## Cross-phase decisions\n\n", "## Cross-phase decisions\n\nUse sqlite everywhere.\n\n", 1)
	}); err != nil {
		e.t.Fatal(err)
	}
}

// epicReady is epicTwoPhases with EPIC.md filled in: an allowed epic handoff.
func epicReady(t *testing.T) *env {
	e := epicTwoPhases(t)
	e.fillEpic("big")
	return e
}

func (e *env) epicHandoffPath() string { return e.loadEpic("big").HandoffPath() }

func (e *env) refused(want ...string) string {
	e.t.Helper()
	_, errOut, code := e.try("epic", "handoff", "big", "--file", e.writeTemp("n.md", "notes\n"))
	if code != 1 {
		e.t.Fatalf("exit %d, want refusal; stderr %q", code, errOut)
	}
	if !strings.Contains(errOut, plan.EpicHandoffAllowed) {
		e.t.Fatalf("refusal doesn't end with the allowed sentence: %q", errOut)
	}
	for _, w := range want {
		if !strings.Contains(errOut, w) {
			e.t.Fatalf("refusal missing %q: %q", w, errOut)
		}
	}
	if _, err := os.Stat(e.epicHandoffPath()); err == nil {
		e.t.Fatal("HANDOFF.md written despite the refusal")
	}
	return errOut
}

func TestEpicHandoffWrites(t *testing.T) {
	e := epicReady(t)
	e.run("use", e.phaseName("beta")) // current moves to phase 1 afterwards
	out := e.run("epic", "handoff", "big", "--file", e.writeTemp("n.md", "start with phase 1\n## not a heading boundary\n"))
	if !strings.Contains(out, "wrote ") || !strings.Contains(out, handoffReminder) {
		t.Fatalf("out: %s", out)
	}
	md := e.readFile(e.epicHandoffPath())
	for _, want := range []string{
		"# Epic handoff: big", "base `develop`", "max_workers 2",
		"## Goal\n\nShip the big thing.", "## Cross-phase decisions\n\nUse sqlite everywhere.",
		"| 1 | " + e.phaseName("alpha") + " | Alpha | - | 2 |",
		"| 2 | " + e.phaseName("beta") + " | Beta | 02 | 2 |",
		"## Director notes\n\nstart with phase 1\n## not a heading boundary",
		render_readFirst,
	} {
		if !strings.Contains(md, want) {
			t.Fatalf("HANDOFF.md missing %q:\n%s", want, md)
		}
	}
	if got := plan.ReadCurrent(e.repoDir()); got != e.phaseName("alpha") {
		t.Fatalf("current = %q, want phase 1", got)
	}
	log, _ := e.loadEpic("big").ReadLog()
	if last := log[len(log)-1]; last.Type != "handoff" || last.By != "prstk" {
		t.Fatalf("last epic LOG entry: %+v", last)
	}
	// A second handoff lists only the LOG entries since the first.
	e.run("epic", "handoff", "big")
	md = e.readFile(e.epicHandoffPath())
	if !strings.Contains(md, "## Epic LOG since the last epic handoff\n\nnothing\n") || strings.Contains(md, "## Director notes") {
		t.Fatalf("second handoff:\n%s", md)
	}
	// Notes survive into --print.
	e.run("epic", "handoff", "big", "--file", e.writeTemp("n2.md", "second notes\n"))
	if p := e.run("epic", "handoff", "big", "--print"); !strings.Contains(p, "second notes") || !strings.Contains(p, "live state as of") {
		t.Fatalf("print:\n%s", p)
	}
}

const render_readFirst = "## Read first"

func TestEpicHandoffPrintIsReadOnly(t *testing.T) {
	e := epicTwoPhases(t) // not even fillable: print has no gate
	out := e.run("epic", "handoff", "big", "--print")
	if !strings.Contains(out, "# Epic handoff: big") || !strings.Contains(out, "## Goal\n\n_empty_") {
		t.Fatalf("print:\n%s", out)
	}
	if _, err := os.Stat(e.epicHandoffPath()); err == nil {
		t.Fatal("--print wrote HANDOFF.md")
	}
	if _, _, code := e.try("epic", "handoff", "big", "--print", "--file", e.writeTemp("n.md", "x")); code != 2 {
		t.Fatalf("--print with --file: exit %d, want 2", code)
	}
}

func TestEpicHandoffRefusesEmptyEpicSections(t *testing.T) {
	e := epicTwoPhases(t)
	e.refused("EPIC.md ## Goal is empty", "EPIC.md ## Phase split is empty")
	e.fillEpic("big")
	e.run("epic", "handoff", "big")
}

func TestEpicHandoffRefusesValidationErrors(t *testing.T) {
	e := epicReady(t)
	p := e.phaseIn("beta").PR("02")
	p.Parent = "99"
	if err := p.Save(); err != nil {
		t.Fatal(err)
	}
	e.refused("phase 2 ("+e.phaseName("beta")+")", `parent "99" does not exist`)
	// The healthy phase isn't named.
	if _, errOut, _ := e.try("epic", "handoff", "big"); strings.Contains(errOut, "phase 1 (") {
		t.Fatalf("healthy phase named: %s", errOut)
	}
}

func TestEpicHandoffRefusesEmptyAndUnanchoredPhases(t *testing.T) {
	// Way around 1: a phase added after a handoff. The next handoff re-checks.
	e := epicReady(t)
	e.run("epic", "handoff", "big")
	if err := os.Remove(e.epicHandoffPath()); err != nil {
		t.Fatal(err)
	}
	e.run("epic", "phase", "big", "3", "gamma", "--title", "Gamma")
	e.refused("phase 3 ("+e.phaseName("gamma")+")", "it has no PRs", "no anchor")
	e.run("add", "01", "one", "--title", "One", "--initiative="+e.phaseName("gamma"))
	e.run("epic", "anchor", "big", "3", "02") // phase 2's PR 02
	e.run("epic", "handoff", "big")
}

func TestEpicHandoffRefusesStartedAndWorker(t *testing.T) {
	for _, st := range []plan.Status{plan.InProgress, plan.DirectorReview, plan.AwaitingYou, plan.Merged} {
		e := epicReady(t)
		e.setSpecStatus("beta", "01", st)
		e.refused("phase 2 ("+e.phaseName("beta")+")", "PRs have started")
	}
	// Way around 2: status edited back to planned, worker field left behind.
	e := epicReady(t)
	p := e.phaseIn("alpha").PR("01")
	p.Worker = "w1"
	if err := p.Save(); err != nil {
		t.Fatal(err)
	}
	e.refused("phase 1 ("+e.phaseName("alpha")+")", "01 (w1, planned)")
	p = e.phaseIn("alpha").PR("01")
	p.Worker = ""
	if err := p.Save(); err != nil {
		t.Fatal(err)
	}
	e.run("epic", "handoff", "big")
}

func TestEpicHandoffRefusesArchivedAndMissingPhase(t *testing.T) {
	e := epicReady(t)
	if err := os.RemoveAll(filepath.Join(e.repoDir(), e.phaseName("beta"))); err != nil {
		t.Fatal(err)
	}
	e.refused("phase 2 ("+e.phaseName("beta")+")", "not found")
}

func TestEpicHandoffWarningsAreAllowedAndListed(t *testing.T) {
	// Way around 3: a warning (evidence without a section) doesn't refuse.
	e := epicReady(t)
	p := e.phaseIn("alpha").PR("01")
	p.Evidence = plan.EvidenceScreenshots
	if err := p.Save(); err != nil {
		t.Fatal(err)
	}
	e.run("epic", "handoff", "big")
	md := e.readFile(e.epicHandoffPath())
	if !strings.Contains(md, "## Warnings\n\n- phase 1: 01: evidence is screenshots") {
		t.Fatalf("warnings not listed:\n%s", md)
	}
}

func TestEpicHandoffSectionsIgnoreComments(t *testing.T) {
	e := epicTwoPhases(t)
	ep := e.loadEpic("big")
	if err := ep.SaveBody(func(old string) string {
		return strings.Replace(old, "## Goal\n\n", "## Goal\n\n<!-- todo -->\n\n", 1)
	}); err != nil {
		t.Fatal(err)
	}
	e.refused("EPIC.md ## Goal is empty")
}

// ---- resume: hook and phase handoff ----

func (e *env) epicHook() string {
	e.t.Helper()
	out, errOut, code := e.hook(`{"session_id":"s1","cwd":"`+e.repo+`"}`, nil, e.repo)
	if code != 0 || errOut != "" {
		e.t.Fatalf("hook exit %d stderr %q", code, errOut)
	}
	return out
}

func TestEpicHookResumesEpicHandoff(t *testing.T) {
	e := epicReady(t)
	e.run("epic", "handoff", "big", "--file", e.writeTemp("n.md", "epic notes\n"))
	out := e.epicHook()
	if !strings.HasPrefix(out, "prstk: resuming epic big (phase 1 current)") ||
		!strings.Contains(out, "# Epic handoff: big") || !strings.Contains(out, "epic notes") {
		t.Fatalf("hook:\n%s", out)
	}
}

func TestEpicHookPrefersTheNewerHandoff(t *testing.T) {
	e := epicReady(t)
	e.run("epic", "handoff", "big", "--file", e.writeTemp("n.md", "epic notes\n"))
	// Way around 4: the phase's own handoff is newer than the epic's.
	e.run("handoff", "--file", e.writeTemp("p.md", "phase notes\n"))
	epicPath := e.loadEpic("big").HandoffPath()
	phasePath := e.phaseIn("alpha").HandoffPath()
	old, newer := time.Now().Add(-2*time.Hour), time.Now().Add(-time.Hour)
	if err := os.Chtimes(epicPath, old, old); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(phasePath, newer, newer); err != nil {
		t.Fatal(err)
	}
	out := e.epicHook()
	if !strings.HasPrefix(out, "prstk: resuming initiative ") || !strings.Contains(out, "phase notes") || strings.Contains(out, "# Epic handoff") {
		t.Fatalf("phase handoff expected:\n%s", out)
	}
	// And back: the epic handoff newer wins again.
	if err := os.Chtimes(epicPath, time.Now(), time.Now()); err != nil {
		t.Fatal(err)
	}
	if out := e.epicHook(); !strings.HasPrefix(out, "prstk: resuming epic big") {
		t.Fatalf("epic handoff expected:\n%s", out)
	}
	// Equal times: the phase's own handoff wins.
	if err := os.Chtimes(epicPath, newer, newer); err != nil {
		t.Fatal(err)
	}
	if out := e.epicHook(); !strings.HasPrefix(out, "prstk: resuming initiative ") {
		t.Fatalf("phase handoff expected on a tie:\n%s", out)
	}
}

func TestPhaseHandoffCarriesEpicSummary(t *testing.T) {
	e := epicReady(t)
	e.run("handoff", "--file", e.writeTemp("p.md", "phase notes\n")) // phase 1 is current
	for name, out := range map[string]string{"hook": e.epicHook(), "print": e.run("handoff", "--print")} {
		for _, want := range []string{
			"## Epic: big", "Ship the big thing.", "Use sqlite everywhere.",
			"| 2 | " + e.phaseName("beta") + " | Beta | 02 | 2 |",
		} {
			if !strings.Contains(out, want) {
				t.Fatalf("%s missing %q:\n%s", name, want, out)
			}
		}
	}
	// The written HANDOFF.md stays as before: no epic summary in the file.
	if strings.Contains(e.readFile(e.phaseIn("alpha").HandoffPath()), "## Epic: big") {
		t.Fatal("epic summary written into the phase HANDOFF.md")
	}
	// Notes still round-trip.
	if !strings.Contains(e.run("handoff", "--print"), "phase notes") {
		t.Fatal("phase notes lost")
	}
}

func TestPhaseHandoffShowsEpicWideSlots(t *testing.T) {
	e := epicReady(t)
	e.setSpecStatus("beta", "01", plan.InProgress)
	e.setSpecStatus("alpha", "01", plan.InProgress)
	out := e.run("handoff", "--print")
	if !strings.Contains(out, "(2/2 used)") {
		t.Fatalf("epic-wide slots not shown:\n%s", out)
	}
}

func TestEpicHandoffNonEpicUnchanged(t *testing.T) {
	e := newEnv(t).planned()
	e.run("handoff", "--file", e.writeTemp("n.md", "notes\n"))
	if out := e.epicHook(); strings.Contains(out, "## Epic") || !strings.HasPrefix(out, "prstk: resuming initiative ") {
		t.Fatalf("hook:\n%s", out)
	}
}
