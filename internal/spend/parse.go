package spend

import (
	"bytes"
	"encoding/json"
	"time"

	"github.com/sturlabragason/fleet/internal/tools"
)

// A record is what one line of a session file says.
type record struct {
	sp Spend
	// id dedupes: Claude writes one transcript line per content block, so a
	// reply with text and a tool call is two lines carrying the same message
	// id and the same usage. Only the first of a run is counted.
	id string
	// snapshot marks a running total the tool keeps for itself (Claude's
	// `cost-state`). It replaces the token fields instead of adding to them.
	snapshot bool
}

// A parser reads one session-file format. tags prefilter: a line matching
// none of them is skipped unparsed, which is nearly all of them.
type parser struct {
	tags [][]byte
	line func(b []byte) (record, bool)
}

// Kind names a session-file format. Profiles map onto it by their status
// pattern set, so a copilot variant needs no code here.
type Kind string

const (
	Copilot Kind = tools.FamilyCopilot
	Claude  Kind = tools.FamilyClaude
	// Pi is a Pi session file (~/.pi/agent/sessions/*/<ts>_<id>.jsonl, ADR-148).
	Pi Kind = tools.FamilyPi
	// ACP is fleet's own transcript of an ACP agent (~/.fleet/acp/<name>.jsonl),
	// for a tool that keeps no usage log fleet can read (agy): one usage
	// entry per turn, from the session/prompt response.
	ACP Kind = "acp"
)

// quotaKey and callSuccess find Copilot's quota snapshot: a
// model.model_call_success event, written now and then, whose line also
// holds the whole request, so only the snapshot object is decoded.
var (
	quotaKey    = []byte(`"quotaSnapshots":`)
	callSuccess = []byte(`{"type":"model.model_call_success"`)
)

func parserFor(k Kind) (parser, bool) {
	switch k {
	case Copilot:
		return parser{tags: [][]byte{[]byte(`"session.usage_record"`), []byte(`"session.compaction_complete"`), quotaKey}, line: copilotLine}, true
	case Claude:
		return parser{tags: [][]byte{[]byte(`"output_tokens"`), []byte(`"cost-state"`), []byte(`"compact_boundary"`)}, line: claudeLine}, true
	case ACP:
		return parser{tags: [][]byte{[]byte(`"kind":"usage"`)}, line: acpLine}, true
	case Pi:
		return parser{tags: [][]byte{[]byte(`"usage":{`)}, line: piLine}, true
	}
	return parser{}, false
}

// nanoAIU is how many nano AI units make one AI credit.
const nanoAIU = 1e9

func copilotQuota(b []byte) (record, bool) {
	i := bytes.Index(b, quotaKey)
	if i < 0 || !bytes.HasPrefix(b, callSuccess) {
		return record{}, false
	}
	var snaps struct {
		Premium *struct {
			Unlimited bool      `json:"isUnlimitedEntitlement"`
			Left      float64   `json:"remainingPercentage"`
			Reset     time.Time `json:"resetDate"`
		} `json:"premium_interactions"`
	}
	if json.NewDecoder(bytes.NewReader(b[i+len(quotaKey):])).Decode(&snaps) != nil || snaps.Premium == nil {
		return record{}, false
	}
	p := snaps.Premium
	return record{sp: Spend{Quota: &Quota{Unlimited: p.Unlimited, LeftPct: p.Left, Resets: p.Reset}}}, true
}

func copilotLine(b []byte) (record, bool) {
	if bytes.HasPrefix(b, callSuccess) {
		return copilotQuota(b)
	}
	var ev struct {
		Type string `json:"type"`
		Data struct {
			// session.compaction_complete
			Success    bool  `json:"success"`
			TokenLimit int64 `json:"tokenLimit"`
			PostTokens int64 `json:"postCompactionTokens"`
			PreTokens  int64 `json:"preCompactionTokens"`
			// The summarising call, billed but never a usage_record (ADR-79).
			Used *struct {
				InputTokens      int64 `json:"inputTokens"`
				OutputTokens     int64 `json:"outputTokens"`
				CacheReadTokens  int64 `json:"cacheReadTokens"`
				CacheWriteTokens int64 `json:"cacheWriteTokens"`
				CopilotUsage     struct {
					TotalNanoAIU float64 `json:"totalNanoAiu"`
				} `json:"copilotUsage"`
			} `json:"compactionTokensUsed"`
			// session.usage_record
			Usage struct {
				Model            string `json:"model"`
				InputTokens      int64  `json:"inputTokens"`
				OutputTokens     int64  `json:"outputTokens"`
				CacheReadTokens  int64  `json:"cacheReadTokens"`
				CacheWriteTokens int64  `json:"cacheWriteTokens"`
				MaxPromptTokens  int64  `json:"maxPromptTokens"`
				InteractionType  string `json:"interactionType"`
				CopilotUsage     struct {
					TotalNanoAIU float64 `json:"totalNanoAiu"`
				} `json:"copilotUsage"`
			} `json:"usage"`
		} `json:"data"`
		ID string `json:"id"` // event id: one per call, so never a duplicate
	}
	if json.Unmarshal(b, &ev) != nil {
		return record{}, false
	}
	switch ev.Type {
	case "session.compaction_complete":
		var sp Spend
		if u := ev.Data.Used; u != nil {
			// A failed attempt that made the call still cost it.
			sp = Spend{Input: max(u.InputTokens-u.CacheReadTokens-u.CacheWriteTokens, 0),
				Output: u.OutputTokens, CacheRead: u.CacheReadTokens, CacheWrite: u.CacheWriteTokens,
				AIC: u.CopilotUsage.TotalNanoAIU / nanoAIU, HasAIC: true}
		}
		if ev.Data.Success {
			sp.Compactions, sp.Context = 1, percent(ev.Data.PostTokens, ev.Data.TokenLimit)
			sp.Prompt, sp.CompactedAt = ev.Data.PostTokens, ev.Data.PreTokens
		}
		if !sp.Any() && sp.Compactions == 0 {
			return record{}, false
		}
		return record{sp: sp, id: ev.ID}, true
	case "session.usage_record":
	default:
		return record{}, false
	}
	u := ev.Data.Usage
	// A subagent call runs in its own context, so only the agent's own
	// calls say how full its context is.
	ctx, prompt := 0, int64(0)
	if u.InteractionType != "conversation-subagent" {
		ctx, prompt = percent(u.InputTokens, u.MaxPromptTokens), u.InputTokens
	}
	// inputTokens already contains the cached ones; keep each in one field.
	fresh := max(u.InputTokens-u.CacheReadTokens-u.CacheWriteTokens, 0)
	return record{sp: Spend{
		Calls: 1, Input: fresh, Output: u.OutputTokens,
		CacheRead: u.CacheReadTokens, CacheWrite: u.CacheWriteTokens,
		AIC: u.CopilotUsage.TotalNanoAIU / nanoAIU, HasAIC: true, Model: u.Model,
		Context: ctx, Prompt: prompt,
	}, id: ev.ID}, true
}

// percent is n of limit in whole percent, 0 when limit is unknown.
func percent(n, limit int64) int {
	if limit <= 0 || n <= 0 {
		return 0
	}
	return int(min(n*100/limit, 100))
}

func claudeLine(b []byte) (record, bool) {
	var ev struct {
		Type     string `json:"type"`
		Subtype  string `json:"subtype"`
		UUID     string `json:"uuid"`
		Side     bool   `json:"isSidechain"`
		Metadata struct {
			Trigger    string `json:"trigger"`
			PreTokens  int64  `json:"preTokens"`
			PostTokens int64  `json:"postTokens"`
		} `json:"compactMetadata"`
		APIError string `json:"apiError"`
		Params   struct {
			Info struct {
				ResetsAt int64  `json:"resetsAt"`
				Type     string `json:"rateLimitType"`
			} `json:"rate_limit_info"`
		} `json:"apiErrorParams"`
		Message struct {
			ID    string `json:"id"`
			Model string `json:"model"`
			Usage struct {
				InputTokens         int64 `json:"input_tokens"`
				OutputTokens        int64 `json:"output_tokens"`
				CacheReadTokens     int64 `json:"cache_read_input_tokens"`
				CacheCreationTokens int64 `json:"cache_creation_input_tokens"`
			} `json:"usage"`
		} `json:"message"`
		// cost-state is the running total newer Claude Code keeps per model.
		ModelUsage map[string]struct {
			InputTokens         int64 `json:"inputTokens"`
			OutputTokens        int64 `json:"outputTokens"`
			CacheReadTokens     int64 `json:"cacheReadInputTokens"`
			CacheCreationTokens int64 `json:"cacheCreationInputTokens"`
		} `json:"modelUsage"`
	}
	if json.Unmarshal(b, &ev) != nil {
		return record{}, false
	}
	switch ev.Type {
	case "system":
		if ev.Subtype != "compact_boundary" || ev.Metadata.Trigger == "idle" {
			return record{}, false
		}
		m := ev.Metadata
		return record{sp: Spend{Compactions: 1, Prompt: m.PostTokens, CompactedAt: m.PreTokens}, id: ev.UUID}, true
	case "cost-state":
		if len(ev.ModelUsage) == 0 {
			return record{}, false
		}
		var sp Spend
		for model, u := range ev.ModelUsage {
			sp.Input += u.InputTokens
			sp.Output += u.OutputTokens
			sp.CacheRead += u.CacheReadTokens
			sp.CacheWrite += u.CacheCreationTokens
			sp.Model = model
		}
		return record{sp: sp, snapshot: true}, true
	case "assistant":
		if ev.Message.Model == "<synthetic>" {
			// An API error, not a billed call; a usage limit is kept.
			if i := ev.Params.Info; ev.APIError == "usage_limit_reached" && i.ResetsAt > 0 {
				return record{sp: Spend{Limit: &Limit{Until: time.Unix(i.ResetsAt, 0), Kind: i.Type}}}, true
			}
			return record{}, false
		}
		u := ev.Message.Usage
		sp := Spend{
			Calls: 1, Input: u.InputTokens, Output: u.OutputTokens,
			CacheRead: u.CacheReadTokens, CacheWrite: u.CacheCreationTokens,
			Model: ev.Message.Model,
		}
		if !ev.Side {
			sp.Prompt = u.InputTokens + u.CacheReadTokens + u.CacheCreationTokens
		}
		return record{sp: sp, id: ev.Message.ID}, true
	}
	return record{}, false
}

// acpLine reads a usage entry of an ACP transcript. A record is a turn, not
// a model call: the protocol reports usage per turn.
func acpLine(b []byte) (record, bool) {
	var e struct {
		Kind  string `json:"kind"`
		Usage *struct {
			InputTokens       int64 `json:"inputTokens"`
			OutputTokens      int64 `json:"outputTokens"`
			CachedReadTokens  int64 `json:"cachedReadTokens"`
			CachedWriteTokens int64 `json:"cachedWriteTokens"`
			TotalTokens       int64 `json:"totalTokens"`
		} `json:"usage"`
	}
	if json.Unmarshal(b, &e) != nil || e.Kind != "usage" || e.Usage == nil {
		return record{}, false
	}
	u := e.Usage
	in := u.InputTokens
	// agy counts cached tokens apart from input; an agent whose total shows
	// they are inside input has them taken out, so each is counted once.
	if cached := u.CachedReadTokens + u.CachedWriteTokens; cached > 0 && u.TotalTokens == u.InputTokens+u.OutputTokens && in >= cached {
		in -= cached
	}
	return record{sp: Spend{Calls: 1, Input: in, Output: u.OutputTokens,
		CacheRead: u.CachedReadTokens, CacheWrite: u.CachedWriteTokens}}, true
}

// piLine reads a Pi session entry that carries usage: an assistant message
// (one call), a usage entry (cache warming and the like), or the summary
// call of a compaction or branch summary. Pi keeps each token kind apart,
// so nothing is taken out of input. Its cost in dollars is not kept: Spend
// has no unit for it.
func piLine(b []byte) (record, bool) {
	type usage struct {
		Input      int64 `json:"input"`
		Output     int64 `json:"output"`
		CacheRead  int64 `json:"cacheRead"`
		CacheWrite int64 `json:"cacheWrite"`
	}
	var e struct {
		Type    string `json:"type"`
		ID      string `json:"id"`
		Model   string `json:"model"`
		Usage   *usage `json:"usage"`
		Message struct {
			Role  string `json:"role"`
			Model string `json:"model"`
			Usage *usage `json:"usage"`
		} `json:"message"`
	}
	if json.Unmarshal(b, &e) != nil {
		return record{}, false
	}
	u, sp := e.Usage, Spend{Model: e.Model}
	switch e.Type {
	case "message":
		if e.Message.Role != "assistant" {
			return record{}, false
		}
		u, sp = e.Message.Usage, Spend{Calls: 1, Model: e.Message.Model}
	case "compaction":
		sp.Compactions = 1
	case "usage", "branch_summary":
	default:
		return record{}, false
	}
	if u != nil {
		sp.Input, sp.Output, sp.CacheRead, sp.CacheWrite = u.Input, u.Output, u.CacheRead, u.CacheWrite
	}
	if !sp.Any() && sp.Compactions == 0 {
		return record{}, false
	}
	return record{sp: sp, id: e.ID}, true
}

// result is what one pass over a buffer found.
type result struct {
	add      Spend  // records to add to the running total
	snap     Spend  // the newest running total the tool keeps itself
	hasSnap  bool   // a snapshot was seen in this buffer
	atSnap   Spend  // records of this buffer counted up to that snapshot
	lastID   string // the last record id, carried into the next read
	limitSet bool   // a limit or a billed call was seen: add.Limit is the latest word
	consumed int64  // bytes accounted for: everything up to the last newline
}

// scan accumulates the usage records in buf. lastID is the id of the last
// record counted so far, so a duplicate split across two reads is still
// skipped. A half-written last line is left for the next read.
func scan(p parser, buf []byte, lastID string) result {
	end := bytes.LastIndexByte(buf, '\n')
	if end < 0 {
		return result{lastID: lastID}
	}
	out := result{lastID: lastID, consumed: int64(end + 1)}
	for line := range bytes.SplitSeq(buf[:end], []byte("\n")) {
		if !anyTag(p.tags, line) {
			continue
		}
		r, ok := p.line(line)
		if !ok {
			continue
		}
		if r.snapshot {
			out.snap, out.hasSnap, out.atSnap = r.sp, true, out.add
			continue
		}
		if r.id != "" && r.id == out.lastID {
			continue // another content block of a reply already counted
		}
		if r.id != "" {
			out.lastID = r.id
		}
		switch {
		case r.sp.Limit != nil:
			out.add.Limit, out.limitSet = r.sp.Limit, true
			continue
		case r.sp.Calls > 0:
			out.add.Limit, out.limitSet = nil, true
		}
		latest := out.add
		out.add.Add(r.sp)
		out.add.keepLatest(latest, r.sp)
	}
	return out
}

func anyTag(tags [][]byte, line []byte) bool {
	for _, t := range tags {
		if bytes.Contains(line, t) {
			return true
		}
	}
	return false
}
