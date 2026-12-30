package push

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/uskanda/switchboard/inboxapi"
)

// StateMerged is the state in the body of the message that tells of a merge the gate made.
const StateMerged = "merged"

// GateMessage is the FCM data that tells of a change request the merge gate merged (ADR-089): the issue, its title,
// the change request, the commit and the level of the project's merge. It has no category, so no buttons: nothing is
// left to approve or to merge. It carries no text of the review or of the change.
func GateMessage(r inboxapi.GateResult, title string) map[string]string {
	short := strings.TrimPrefix(strings.TrimPrefix(r.Ref, "gh:"), "gl:")
	sigil := "#"
	if strings.HasPrefix(r.Ref, "gl:") {
		sigil = "!"
	}
	sha := r.SHA
	if len(sha) > 7 {
		sha = sha[:7]
	}
	raw, _ := json.Marshal(map[string]any{"ref": r.Ref, "state": StateMerged, "since": r.At.UTC().Format(time.RFC3339Nano),
		"change_number": r.Number, "change_sha": r.SHA, "level": r.Level})
	return map[string]string{
		"title":     short + " merged by the gate",
		"message":   fmt.Sprintf("%s (%s%d %s, %s)", title, sigil, r.Number, sha, r.Level),
		"body":      string(raw),
		"channelId": Channel,
	}
}

// GateMerged tells every device that the merge gate merged a change request. It is sent when the gate merges, not
// when a listing changes: a merge is told once, and a project that only records gets none. Failures are audited and
// stop nothing.
func (n *Notifier) GateMerged(ctx context.Context, r inboxapi.GateResult, title string) {
	devices, err := n.Devices.List()
	if err != nil {
		n.Audit.Log("push.failed", map[string]any{"issue": r.Ref, "kind": StateMerged, "reason": "reading the devices: " + err.Error()})
		return
	}
	data := GateMessage(r, title)
	for _, dev := range devices {
		err := n.Sender.Send(ctx, dev, data)
		switch {
		case err == nil:
		case errors.Is(err, ErrUnregistered):
			_ = n.Devices.Remove(dev)
			n.Audit.Log("push.unregistered", map[string]any{"issue": r.Ref})
		default:
			n.Audit.Log("push.failed", map[string]any{"issue": r.Ref, "kind": StateMerged, "reason": err.Error()})
		}
	}
}
