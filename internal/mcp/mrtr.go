package mcp

// The confirmation dialog for 2026-07-28 clients (ADR-213, ADR-215): a
// stdio server sends no requests, so fleet answers the tools/call with
// resultType input_required and one form elicitation (multi round-trip
// requests, SEP-2322), and the client retries the call with the user's
// answer. The answer counts only with the requestState fleet signed for this
// exact call: an HMAC with a key that never leaves the process, over the
// admiral, the tool, its arguments, the dialog text, an expiry and a nonce
// spent on first use. The model sees neither the key nor the state.

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/sturlabragason/fleet/internal/logx"
)

// errInputRequired ends a tools/call with the call's input_required result.
var errInputRequired = errors.New("input required")

// mrtrKey signs requestState. It is per fleet mcp session: a hot reload
// hands it and the spent nonces to the new binary (mrtrHandoff), so a dialog
// answered just before a self-upgrade still counts (ADR-221).
var mrtrKey = func() []byte {
	k := make([]byte, 32)
	_, _ = rand.Read(k) // crypto/rand.Read never returns an error (Go 1.24+)
	return k
}()

// confirmKey is the inputRequests key of fleet's one question.
const confirmKey = "confirm"

// mrtrState is what requestState carries, signed.
type mrtrState struct {
	Admiral string `json:"a"`
	Tool    string `json:"t"`
	Args    string `json:"g"` // sha256 of the canonical arguments
	Ask     string `json:"q"` // sha256 of the dialog text
	Exp     int64  `json:"e"` // unix seconds
	Nonce   string `json:"n"`
}

// mrtrIn is a modern tools/call's MRTR fields and what the state binds.
type mrtrIn struct {
	tool      string
	args      json.RawMessage
	responses map[string]json.RawMessage
	state     string
	result    map[string]any // the input_required result, once confirm asks
}

// digest is a hex sha256 of canonical JSON (object keys sorted), so a
// client that re-encodes the arguments on retry still matches.
func digest(raw []byte) string {
	var v any
	if json.Unmarshal(raw, &v) == nil {
		if b, err := json.Marshal(v); err == nil {
			raw = b
		}
	}
	return fmt.Sprintf("%x", sha256.Sum256(raw))
}

func sign(body []byte) string {
	m := hmac.New(sha256.New, mrtrKey)
	m.Write(body)
	return base64.RawURLEncoding.EncodeToString(m.Sum(nil))
}

// stateFor is this call's state for gate g.
func (s *Server) stateFor(in *mrtrIn, g gate, now time.Time) mrtrState {
	return mrtrState{Admiral: s.Admiral, Tool: in.tool, Args: digest(in.args), Ask: fmt.Sprintf("%x", sha256.Sum256([]byte(g.dialogText()))),
		Exp: now.Add(s.dialogTTL()).Unix()}
}

// mrtrConfirm is the modern dialog: nil on the user's yes in a retry that
// carries fleet's state for this call, errInputRequired to ask, else the
// refusal. It runs under s.mu (callTool), which guards spent.
func (s *Server) mrtrConfirm(g gate) error {
	if s.cur == nil || s.cur.mrtr == nil {
		return errors.New("not confirmed: fleet could not show its dialog here")
	}
	in, now := s.cur.mrtr, time.Now()
	answer, hasAnswer := in.responses[confirmKey]
	if in.state == "" || !hasAnswer {
		return s.askMRTR(in, g, now)
	}
	if err := s.verifyState(in, g, now); err != nil {
		return err
	}
	return elicitAnswer(answer)
}

// askMRTR fills the call's input_required result: the legacy dialog's
// question and schema, and a fresh signed state.
func (s *Server) askMRTR(in *mrtrIn, g gate, now time.Time) error {
	st := s.stateFor(in, g, now)
	nonce := make([]byte, 16)
	_, _ = rand.Read(nonce) // never fails, see mrtrKey
	st.Nonce = base64.RawURLEncoding.EncodeToString(nonce)
	body, err := json.Marshal(st)
	if err != nil {
		return fmt.Errorf("not confirmed: fleet's dialog state: %w", err)
	}
	in.result = map[string]any{
		"resultType": "input_required",
		"inputRequests": map[string]any{confirmKey: map[string]any{"method": "elicitation/create", "params": map[string]any{
			"mode": "form", "message": g.dialogText(), "requestedSchema": confirmSchema}}},
		"requestState": base64.RawURLEncoding.EncodeToString(body) + "." + sign(body),
	}
	return errInputRequired
}

// verifyState refuses a state that is not fleet's (the spec: requestState
// is attacker-controlled), belongs to another call, expired, or was spent.
func (s *Server) verifyState(in *mrtrIn, g gate, now time.Time) error {
	b64, mac, ok := strings.Cut(in.state, ".")
	body, err := base64.RawURLEncoding.DecodeString(b64)
	var st mrtrState
	if !ok || err != nil || !hmac.Equal([]byte(mac), []byte(sign(body))) || json.Unmarshal(body, &st) != nil {
		return errors.New("not confirmed: the dialog answer did not come with fleet's state for it (fleet may have restarted); call again to ask the user")
	}
	want := s.stateFor(in, g, now)
	if st.Admiral != want.Admiral || st.Tool != want.Tool || st.Args != want.Args || st.Ask != want.Ask {
		return errors.New("not confirmed: the dialog answer was for a different call; call again to ask the user")
	}
	if now.Unix() > st.Exp {
		return errors.New("not confirmed: the dialog answer came too late; call again to ask the user")
	}
	if s.spent == nil {
		s.spent = map[string]int64{}
	}
	for n, exp := range s.spent {
		if now.Unix() > exp {
			delete(s.spent, n)
		}
	}
	if _, used := s.spent[st.Nonce]; used {
		return errors.New("not confirmed: that dialog answer was already used; call again to ask the user")
	}
	s.spent[st.Nonce] = st.Exp
	return nil
}

// envMRTR names the 0600 file under <home>/run/ that carries mrtrKey and the
// spent nonces across a hot reload; the new process reads and deletes it.
const envMRTR = "FLEET_MCP_MRTR"

// mrtrCarry is the handoff file's content.
type mrtrCarry struct {
	Key   []byte           `json:"key"`
	Spent map[string]int64 `json:"spent,omitempty"`
}

// mrtrHandoff writes the handoff file into dir and returns its env entry
// and path, or "" when it could not be written: then answers given before
// the reload are refused with "call again", as before.
func (s *Server) mrtrHandoff(dir string) (env, path string) {
	b, err := json.Marshal(mrtrCarry{Key: mrtrKey, Spent: s.spent})
	if err == nil {
		var f *os.File
		if f, err = os.CreateTemp(dir, "mcp-mrtr-*"); err == nil {
			path = f.Name()
			_, err = f.Write(b)
			if cerr := f.Close(); err == nil {
				err = cerr
			}
		}
	}
	if err != nil {
		logx.For("mcp").Warn("reload: dialog key not handed over", "err", err)
		if path != "" {
			os.Remove(path)
		}
		return "", ""
	}
	return envMRTR + "=" + path, path
}

// takeReloadedMRTR adopts the key and spent nonces a reload handed over and
// deletes the file, so no child inherits it.
func (s *Server) takeReloadedMRTR() {
	path := os.Getenv(envMRTR)
	os.Unsetenv(envMRTR)
	if path == "" || !s.Reloaded {
		return
	}
	if filepath.Base(filepath.Dir(path)) != "run" {
		return
	}
	b, err := os.ReadFile(path)
	os.Remove(path)
	var c mrtrCarry
	if err == nil {
		err = json.Unmarshal(b, &c)
	}
	if err != nil || len(c.Key) != len(mrtrKey) {
		logx.For("mcp").Warn("reload: dialog key not taken over", "err", err)
		return
	}
	mrtrKey, s.spent = c.Key, c.Spent
}
