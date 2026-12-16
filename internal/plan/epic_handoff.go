package plan

import (
	"fmt"
	"regexp"
	"strings"
	"time"
)

// EpicHandoffAllowed says when an epic handoff is allowed. Every refusal ends
// with it.
const EpicHandoffAllowed = "an epic handoff is allowed once every phase's specs are written and validate clean, every phase n ≥ 2 has an anchor, and no PR in any phase has started"

// EpicHandoffPoint is the epic handoff gate. It is nil when an epic handoff
// may be written now, else an error naming every failing phase and ending
// with EpicHandoffAllowed. There is no override. It requires:
//
//  1. every phase's initiative is active and `prstk validate` finds no errors
//     in it (the epic's own rules count too);
//  2. every phase has at least one PR, and every phase n ≥ 2 has an anchor;
//  3. no PR in any phase has started (status past planned, merged included)
//     or has a worker recorded (the worker field is checked as well as the
//     status, so a status edited to look idle doesn't open the gate);
//  4. EPIC.md's ## Goal and ## Phase split have text.
//
// Warnings don't refuse; EpicHandoffWarnings lists them.
func EpicHandoffPoint(e *Epic) error {
	fails, _ := epicHandoffCheck(e, time.Now())
	if len(fails) == 0 {
		return nil
	}
	return fmt.Errorf("refusing: %s; %s", strings.Join(fails, "; "), EpicHandoffAllowed)
}

// EpicHandoffWarnings lists the validation warnings of every phase, each
// prefixed "phase <n>: ".
func EpicHandoffWarnings(e *Epic, now time.Time) []string {
	_, warns := epicHandoffCheck(e, now)
	return warns
}

// epicHandoffCheck returns one failure line per failing phase (and one for
// the epic itself) and the warning lines of every phase that loads.
func epicHandoffCheck(e *Epic, now time.Time) (fails, warns []string) {
	byPhase := map[int][]string{}
	var epicLevel []string
	seen := map[string]bool{}
	add := func(n int, msg string) {
		k := fmt.Sprintf("%d|%s", n, msg)
		if seen[k] {
			return
		}
		seen[k] = true
		if n == 0 {
			epicLevel = append(epicLevel, msg)
		} else {
			byPhase[n] = append(byPhase[n], msg)
		}
	}

	if len(e.Meta.Phases) == 0 {
		add(0, "the epic has no phases")
	}
	for _, sec := range []string{"Goal", "Phase split"} {
		if EpicSection(e.Body(), sec) == "" {
			add(0, fmt.Sprintf("EPIC.md ## %s is empty", sec))
		}
	}

	// The epic's own rules; "phase <n>: " issues belong to that phase.
	for _, is := range e.Validate() {
		if !is.Error {
			continue
		}
		n, msg := splitPhasePrefix(is.Msg)
		add(n, msg)
	}

	for _, p := range e.Meta.Phases {
		n := p.Phase
		_, archived, derr := e.InitiativeDir(n)
		if derr != nil {
			add(n, derr.Error())
			continue
		}
		if archived {
			add(n, "its initiative is archived, not active")
			continue
		}
		in, err := e.LoadPhase(n)
		if err != nil {
			add(n, err.Error())
			continue
		}
		for _, is := range in.Validate(now) {
			msg := is.Msg
			if is.PR != "" {
				msg = is.PR + ": " + msg
			}
			switch {
			case is.Error:
				add(n, msg)
			case strings.HasPrefix(msg, fmt.Sprintf("phase %d has no anchor", n)):
				// refused below as an error
			default:
				warns = append(warns, fmt.Sprintf("phase %d: %s", n, msg))
			}
		}
		if len(in.PRs) == 0 {
			add(n, "it has no PRs")
		}
		if n >= 2 && in.Meta.Anchor == "" {
			add(n, fmt.Sprintf("no anchor (prstk epic anchor %s %d <id>)", e.Slug, n))
		}
		var live []string
		for _, pr := range in.PRs {
			if pr.Status.Started() || pr.Worker != "" {
				w := pr.Worker
				if w == "" {
					w = "no worker recorded"
				}
				live = append(live, fmt.Sprintf("%s (%s, %s)", pr.ID, w, pr.Status))
			}
		}
		if len(live) > 0 {
			add(n, "PRs have started: "+strings.Join(live, ", "))
		}
	}

	for _, p := range e.Meta.Phases {
		if msgs := byPhase[p.Phase]; len(msgs) > 0 {
			name := p.Initiative
			if name == "" {
				name = "?"
			}
			fails = append(fails, fmt.Sprintf("phase %d (%s): %s", p.Phase, name, strings.Join(msgs, ", ")))
		}
		delete(byPhase, p.Phase)
	}
	// Issues about phase numbers EPIC.md doesn't list.
	for n, msgs := range byPhase {
		fails = append(fails, fmt.Sprintf("phase %d: %s", n, strings.Join(msgs, ", ")))
	}
	fails = append(fails, epicLevel...)
	return fails, warns
}

var phasePrefixRe = regexp.MustCompile(`^phase (\d+): (.*)$`)

func splitPhasePrefix(s string) (int, string) {
	if m := phasePrefixRe.FindStringSubmatch(s); m != nil {
		var n int
		fmt.Sscanf(m[1], "%d", &n)
		if n > 0 {
			return n, m[2]
		}
	}
	return 0, s
}

// EpicSection returns the text under EPIC.md's "## <heading>" up to the next
// "## " heading, without the generated phase block and HTML comments,
// trimmed. It is "" when the heading is missing or the section is blank.
func EpicSection(body, heading string) string {
	body = strings.ReplaceAll(body, "\r\n", "\n")
	if i := strings.Index(body, EpicBegin); i >= 0 {
		if j := strings.Index(body[i:], EpicEnd); j >= 0 {
			body = body[:i] + body[i+j+len(EpicEnd):]
		}
	}
	return strings.TrimSpace(htmlCommentRe.ReplaceAllString(Section(body, heading), ""))
}
