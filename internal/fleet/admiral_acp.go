package fleet

import (
	"errors"
	"os"
	"path/filepath"

	"github.com/sturlabragason/fleet/internal/acphost"
	"github.com/sturlabragason/fleet/internal/board"
	"github.com/sturlabragason/fleet/internal/logx"
	"github.com/sturlabragason/fleet/internal/mail"
	"github.com/sturlabragason/fleet/internal/status"
	"github.com/sturlabragason/fleet/internal/supervisor"
	"github.com/sturlabragason/fleet/internal/tools"
)

// AdmiralACPMode is the session mode an admiral on ACP starts in: Copilot's
// agent mode, never plan or autopilot, so a wake is never wrapped as a plan
// request (ADR-227).
const AdmiralACPMode = "https://agentclientprotocol.com/protocol/session-modes#agent"

// AdmiralACPCapable reports whether profile p can run an admiral under
// `fleet acp-host` (ADR-227, ADR-254): its tool can (admiral-acp) and serves
// ACP itself. Copilot's ACP server loads the admiral dir's .mcp.json and
// takes the admiral's own flags, so the admiral keeps its server, rules and
// tools as in tmux.
func AdmiralACPCapable(p tools.Profile) bool {
	return p.Can(tools.CapAdmiralACP) && len(p.ACP) > 0 && len(p.ACPCommand) == 0
}

// AdmiralACPArgv is the admiral pane's command under the acp driver: the
// host, named after the admiral's mailbox, then the tool's ACP argv with
// extra (the admiral's MCP flags). A non-empty resumeID loads that session;
// boot goes to the host's prompt file, sent once the session is up.
func (f *Fleet) AdmiralACPArgv(adm, prof string, p tools.Profile, v tools.Vars, dir, resumeID, boot string, extra []string) ([]string, error) {
	box := mail.BoxOf(adm)
	o := ACPHostOpts{
		Session: resumeID, CopilotEvents: copilotEvents(p), Profile: prof, Admiral: true,
		UnsetEnv: p.ACPUnsetEnv, Mode: p.ACPSessionMode("interactive"),
	}
	if o.Mode == "" {
		o.Mode = AdmiralACPMode
	}
	pf := ACPPromptPath(f.Home, box)
	if resumeID == "" {
		// A fresh session: an earlier host's transcript would name the old
		// session, and its unsent prompt belongs to that one.
		for _, path := range []string{acphost.TranscriptPath(f.Home, box), pf} {
			if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
				logx.For("admiral").Warn("acp: remove stale file", "admiral", adm, "path", path, "err", err)
			}
		}
	}
	if boot != "" {
		if err := os.MkdirAll(filepath.Dir(pf), 0o700); err != nil {
			return nil, err
		}
		if err := os.WriteFile(pf, []byte(boot), 0o600); err != nil {
			return nil, err
		}
	}
	if _, err := os.Stat(pf); err == nil {
		o.PromptFile = pf
	}
	tool := p.ACPArgv(v, tools.Launch{Extra: extra})
	return ACPHostArgv(f.Exe, box, dir, o, tool), nil
}

// admiralOnACP reports whether box is an admiral's mailbox whose admiral
// runs under the acp driver (ADR-227).
func (f *Fleet) admiralOnACP(box string) bool {
	if !mail.IsAdmiralBox(box) {
		return false
	}
	s, ok := supervisor.LoadOf(f.Home, mail.AdmiralOf(box))
	return ok && s.Driver == board.DriverACP
}

// acpAdmiralView is an ACP admiral's pane as a wake sees it: no input box
// to read, the host takes whole prompts and holds them until the turn ends
// (ADR-74, ADR-118); idle comes from the host's state file.
func (f *Fleet) acpAdmiralView(box, pane string) AdmiralView {
	s, ok := status.ReadState(status.StateDir(f.Home), box)
	return AdmiralView{Pane: pane, Idle: ok && s.Status == status.Idle, Working: ok && s.Status == status.Working, Box: true}
}

// SyncACPAdmiralSession keeps an ACP admiral's session.json on the session
// its host's transcript names: the agent picks the id at session/new, so
// fleet learns it only afterwards. It reports whether adm runs on ACP.
func (f *Fleet) SyncACPAdmiralSession(adm string) bool {
	s, ok := supervisor.LoadOf(f.Home, adm)
	if !ok || s.Driver != board.DriverACP {
		return false
	}
	tr := readTranscript(acphost.TranscriptPath(f.Home, mail.BoxOf(adm)), s.SessionID == "")
	if tr.SessionID != "" && tr.SessionID != s.SessionID {
		s.SessionID = tr.SessionID
		if err := supervisor.SaveOf(f.Home, adm, s); err != nil {
			logx.For("admiral").Warn("acp: record session", "admiral", adm, "err", err)
		}
	}
	return true
}

// StopAdmiralHost stops admiral adm's ACP host, if one runs, and waits for
// it to go; with no host it returns at once.
func (f *Fleet) StopAdmiralHost(adm string) { f.acpStop(mail.BoxOf(adm)) }
