package mcp

import (
	"fmt"
	"strings"

	"github.com/sturlabragason/fleet/internal/board"
)

// Spawn replies (fleet#31): every fleet_spawn and fleet_squad_spawn reply
// names the profile and model the agent got, and a queued one says where it
// stands, so a wrong default or a full queue is seen at once.

// spawnProfile is the profile a spawn call uses: its own, else fleet's
// default for dir from config.toml. note ends the reply when the default was
// steered. list names the tool that lists the profiles.
func (s *Server) spawnProfile(p, dir, list string) (prof, note string, err error) {
	if p = strings.TrimSpace(p); p != "" {
		return p, "", nil
	}
	if d, note := s.F.DefaultProfile(dir); d != "" {
		return d, note, nil
	}
	return "", "", fmt.Errorf("profile is required: pass one (%s lists them), or set [defaults] profile in config.toml", list)
}

// spawnLabel is fleet's SpawnLabel: the profile and model.
func (s *Server) spawnLabel(ag *board.Agent) string { return s.F.SpawnLabel(ag) }

// queuedReply is the reply for a spawn that went into the queue.
func (s *Server) queuedReply(ag *board.Agent) string {
	sp := s.F.Spot(ag.Name)
	return fmt.Sprintf("queued %s (%s) in %s: %d ahead of it, %d agents busy, %s %d%s; it starts when a slot frees",
		ag.Name, s.spawnLabel(ag), ag.Dir, sp.Ahead, sp.Busy, sp.Key, sp.Limit, queueNote(ag))
}
