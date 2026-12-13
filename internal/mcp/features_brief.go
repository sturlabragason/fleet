package mcp

import (
	"fmt"
	"strings"
	"time"

	aifleet "github.com/sturlabragason/fleet"
	"github.com/sturlabragason/fleet/internal/mail"
	"github.com/sturlabragason/fleet/internal/tips"
)

// briefFeaturesMax is the most features one brief lists; the rest rotate in
// on later briefs.
const briefFeaturesMax = 6

// featuresBrief is "Features you should be using" (ADR-335): registry
// features nobody has used or declined yet, new ones first, for the main
// admiral; "" when every feature is in use or declined.
func (s *Server) featuresBrief() string {
	if s.box() != mail.Admiral {
		return ""
	}
	now := time.Now()
	rows := tips.ForBrief(s.F.Home, tips.ChangelogADRs(aifleet.Changelog), briefFeaturesMax, now)
	if len(rows) == 0 {
		return ""
	}
	var b strings.Builder
	b.WriteString("## Features you should be using (use them yourself; suggest one when its condition fits; fleet tips features lists all)\n")
	for _, r := range rows {
		tag := ""
		if r.New(now) {
			tag = ", new"
		}
		adr := ""
		if len(r.ADRs) > 0 {
			adr = fmt.Sprintf("ADR-%d, ", r.ADRs[0])
		}
		fmt.Fprintf(&b, "- %s (%s%s%s): user says %q · %s · when %s\n", r.Name, adr, r.Since, tag, r.Say, r.Tool, r.When)
	}
	return b.String() + "\n"
}
