package push

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/uskanda/switchboard/inboxapi"
)

var mergedAt = time.Date(2026, 11, 1, 9, 0, 0, 0, time.UTC)

func merged(ref string) inboxapi.GateResult {
	return inboxapi.GateResult{Ref: ref, Number: 9, SHA: "abc1234def5678", Level: "auto", At: mergedAt}
}

// A merge the gate made is told to every device, at once and once: it does not wait for a listing, and it is no
// state of the issue that a later listing would tell again.
func TestAGateMergeIsSentToEveryDevice(t *testing.T) {
	n, s, _ := newNotifier(t, "dev-a", "dev-b")
	n.GateMerged(context.Background(), merged("gh:o/r#50"), "Add a flag")
	if got := strings.Join(s.titles(), ","); got != "dev-a:o/r#50 merged by the gate,dev-b:o/r#50 merged by the gate" {
		t.Fatalf("sent = %s", got)
	}
}

// The message names the issue, its title, the change request, the commit and the level. It has no buttons: there
// is nothing left to approve or merge. It carries no text of the review or of the change.
func TestTheGateMessageNamesWhatWasMerged(t *testing.T) {
	d := GateMessage(merged("gh:o/r#50"), "Add a flag")
	if d["title"] != "o/r#50 merged by the gate" || d["message"] != "Add a flag (#9 abc1234, auto)" || d["channelId"] != Channel {
		t.Fatalf("data = %v", d)
	}
	if _, has := d["categoryId"]; has {
		t.Fatalf("the gate's message has buttons: %v", d)
	}
	p := payload(t, d)
	if p["ref"] != "gh:o/r#50" || p["state"] != "merged" || p["since"] != "2026-11-01T09:00:00Z" || p["change_number"] != float64(9) ||
		p["change_sha"] != "abc1234def5678" || p["level"] != "auto" || len(p) != 6 {
		t.Fatalf("payload = %v", p)
	}
	// A merge request is named as GitLab names it.
	if d := GateMessage(merged("gl:nas/tools/sb#7"), "Fix the build"); d["title"] != "nas/tools/sb#7 merged by the gate" || d["message"] != "Fix the build (!9 abc1234, auto)" {
		t.Fatalf("data = %v", d)
	}
}

func TestAGateMessageThatFailsIsAuditedAndTheOtherDevicesStillGetIt(t *testing.T) {
	n, s, a := newNotifier(t, "dev-a", "dev-b")
	s.fail = map[string]error{"dev-a": errors.New("503")}
	n.GateMerged(context.Background(), merged("gh:o/r#50"), "Add a flag")
	if got := strings.Join(s.titles(), ","); got != "dev-b:o/r#50 merged by the gate" {
		t.Fatalf("sent = %s", got)
	}
	if len(a.events) != 1 || a.events[0] != "push.failed" || a.fields[0]["issue"] != "gh:o/r#50" || a.fields[0]["kind"] != "merged" {
		t.Fatalf("audit = %v %v", a.events, a.fields)
	}
	// A device the service no longer knows is removed.
	n, s, a = newNotifier(t, "dev-a", "dev-b")
	s.fail = map[string]error{"dev-a": ErrUnregistered}
	n.GateMerged(context.Background(), merged("gh:o/r#50"), "Add a flag")
	if left, _ := n.Devices.List(); len(left) != 1 || left[0] != "dev-b" || len(a.events) != 1 || a.events[0] != "push.unregistered" {
		t.Fatalf("devices = %v, audit = %v", left, a.events)
	}
}
