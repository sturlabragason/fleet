package main

import (
	"strconv"

	"github.com/sturlabragason/fleet/internal/fleet"
	"github.com/sturlabragason/fleet/internal/logx"
	"github.com/sturlabragason/fleet/internal/mail"
	"github.com/sturlabragason/fleet/internal/mcp"
	"github.com/sturlabragason/fleet/internal/status"
)

// hookMail hands a working agent its unread fleet mail after a tool call, as
// the hook's additionalContext, so a message lands mid-turn instead of at the
// next idle nudge (ADR-350). The messages are marked read, as fleet_inbox
// does. Mail too long for the tool's cap stays unread and gets a one-line
// pointer to fleet_inbox, once per batch, like the idle nudge. Off with
// [defaults] hook_mail = false; admirals read their own reports.
func hookMail(f *fleet.Fleet, agent string, p status.Payload) {
	if !f.Prefs.HookMail() || mail.IsAdmiralBox(agent) {
		return
	}
	box := f.Mail()
	ms := box.Peek(agent)
	if len(ms) == 0 {
		return
	}
	claude := p.PermissionMode != ""
	if len(mcp.RenderInbox(ms, false)) > status.ContextMax {
		if n, ok, err := box.ClaimNudge(agent); err == nil && ok {
			_, _ = hookOut.Write(status.ContextJSON(mcp.InboxHeader+" "+strconv.Itoa(n)+" unread, too long to show here: call fleet_inbox now.", claude))
		}
		return
	}
	ms, err := box.Inbox(agent, false, 0)
	if err != nil {
		logx.For("status").Warn("hook mail", "agent", agent, "err", err)
		return
	}
	if len(ms) == 0 {
		return
	}
	text := mcp.RenderInbox(ms, false)
	if len(text) > status.ContextMax {
		text = text[:status.ContextMax] + "\n[cut: fleet_inbox all=true shows the rest]"
	}
	_, _ = hookOut.Write(status.ContextJSON(text, claude))
}
