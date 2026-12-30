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

// StateMerged is the state in the body of the message that tells of a merge the gate made, and StateDemoted of the
// one that tells of a level the gate lowered.
const (
	StateMerged  = "merged"
	StateDemoted = "demoted"
)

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

// DemotionMessage is the FCM data that tells of a project whose level the merge gate lowered (ADR-089): the project,
// the level before (from) and now, the cause, and the change request whose merge was the cause. The body's ref is
// the issue of that merge, so that an app that does not know the message opens it; project is what was lowered. It
// has no category, so no buttons: a level is put back on the host of the inbox service only.
func DemotionMessage(d inboxapi.GateDemotion, from string) map[string]string {
	short := strings.TrimPrefix(strings.TrimPrefix(d.Ref, "gh:"), "gl:")
	sigil := "#"
	if strings.HasPrefix(d.Ref, "gl:") {
		sigil = "!"
	}
	message := fmt.Sprintf("The CI of the base branch failed after %s%d", sigil, d.Number)
	if d.Cause == inboxapi.GateCauseRevert {
		message = fmt.Sprintf("%s%d was reverted", sigil, d.Number)
	}
	raw, _ := json.Marshal(map[string]any{"ref": d.Issue, "state": StateDemoted, "since": d.At.UTC().Format(time.RFC3339Nano),
		"project": d.Ref, "from": from, "level": d.Level, "cause": d.Cause, "change_number": d.Number})
	return map[string]string{
		"title":     fmt.Sprintf("%s: merge lowered to %s", short, d.Level),
		"message":   fmt.Sprintf("%s (%s to %s)", message, from, d.Level),
		"body":      string(raw),
		"channelId": Channel,
	}
}

// GateDemoted tells every device that the merge gate lowered the level of a project, from from. It is sent when the
// level is lowered, once. Failures are audited and stop nothing.
func (n *Notifier) GateDemoted(ctx context.Context, d inboxapi.GateDemotion, from string) {
	devices, err := n.Devices.List()
	if err != nil {
		n.Audit.Log("push.failed", map[string]any{"project": d.Ref, "kind": StateDemoted, "reason": "reading the devices: " + err.Error()})
		return
	}
	data := DemotionMessage(d, from)
	for _, dev := range devices {
		err := n.Sender.Send(ctx, dev, data)
		switch {
		case err == nil:
		case errors.Is(err, ErrUnregistered):
			_ = n.Devices.Remove(dev)
			n.Audit.Log("push.unregistered", map[string]any{"project": d.Ref})
		default:
			n.Audit.Log("push.failed", map[string]any{"project": d.Ref, "kind": StateDemoted, "reason": err.Error()})
		}
	}
}
