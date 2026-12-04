package peer

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/sturlabragason/fleet/internal/peer/proto"
)

// fakeRelay implements proto/relayapi.go in memory.
type fakeRelay struct {
	mu      sync.Mutex
	reg     map[string]bool
	invites map[string]int64 // ticket hash -> exp
	envs    map[string][]proto.Envelope
	blobs   map[string][]byte
	paths   []string // every request path, in order
	srv     *httptest.Server
}

func newFakeRelay(t *testing.T) *fakeRelay {
	t.Helper()
	r := &fakeRelay{reg: map[string]bool{}, invites: map[string]int64{}, envs: map[string][]proto.Envelope{}, blobs: map[string][]byte{}}
	r.srv = httptest.NewServer(http.HandlerFunc(r.serve))
	t.Cleanup(r.srv.Close)
	return r
}

func (r *fakeRelay) allow(id string) { r.mu.Lock(); r.reg[id] = true; r.mu.Unlock() }

func fail(w http.ResponseWriter, code int, msg string) {
	w.WriteHeader(code)
	json.NewEncoder(w).Encode(proto.ErrorResp{Error: msg})
}

func (r *fakeRelay) serve(w http.ResponseWriter, q *http.Request) {
	body, _ := io.ReadAll(q.Body)
	r.mu.Lock()
	r.paths = append(r.paths, q.URL.Path)
	r.mu.Unlock()
	if q.URL.Path == proto.PathHealth {
		io.WriteString(w, "ok")
		return
	}
	caller, err := proto.VerifyRequest(q.Header.Get(proto.AuthHeader), q.Method, q.URL.Path, body)
	if err != nil {
		fail(w, 401, err.Error())
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if q.URL.Path == proto.PathRegister && q.Method == http.MethodPost {
		var req proto.RegisterReq
		json.Unmarshal(body, &req)
		h := proto.TicketHash(req.Ticket)
		if exp, ok := r.invites[h]; !ok || exp < proto.Now().Unix() {
			fail(w, 403, "invite ticket unknown")
			return
		}
		delete(r.invites, h)
		r.reg[caller] = true
		w.WriteHeader(204)
		return
	}
	if !r.reg[caller] {
		fail(w, 403, "not registered")
		return
	}
	switch {
	case q.URL.Path == proto.PathInvite && q.Method == http.MethodPost:
		var req proto.InviteReq
		json.Unmarshal(body, &req)
		r.invites[req.TicketHash] = req.Exp
		w.WriteHeader(204)
	case q.URL.Path == proto.PathEnv && q.Method == http.MethodPost:
		var e proto.Envelope
		if json.Unmarshal(body, &e) != nil || e.Verify() != nil || e.From != caller {
			fail(w, 400, "bad envelope")
			return
		}
		if !r.reg[e.To] {
			fail(w, 404, "recipient is not registered")
			return
		}
		if len(body) > proto.MaxEnvelope {
			fail(w, 413, "too large")
			return
		}
		r.envs[e.To] = append(r.envs[e.To], e)
		w.WriteHeader(202)
	case q.URL.Path == proto.PathEnv && q.Method == http.MethodGet:
		envs := r.envs[caller]
		if len(envs) > proto.MaxPollBatch {
			envs = envs[:proto.MaxPollBatch]
		}
		json.NewEncoder(w).Encode(proto.PollResp{Envs: append([]proto.Envelope{}, envs...)})
	case q.URL.Path == proto.PathAck && q.Method == http.MethodPost:
		var req proto.AckReq
		json.Unmarshal(body, &req)
		drop := map[string]bool{}
		for _, id := range req.IDs {
			drop[id] = true
		}
		var keep []proto.Envelope
		for _, e := range r.envs[caller] {
			if !drop[e.ID] {
				keep = append(keep, e)
			}
		}
		r.envs[caller] = keep
		w.WriteHeader(204)
	case strings.HasPrefix(q.URL.Path, proto.PathBlob):
		id := strings.TrimPrefix(q.URL.Path, proto.PathBlob)
		if q.Method == http.MethodPut {
			if proto.BlobID(body) != id || len(body) > proto.MaxBlob {
				fail(w, 400, "bad blob")
				return
			}
			r.blobs[id] = body
			w.WriteHeader(204)
			return
		}
		b, ok := r.blobs[id]
		if !ok {
			fail(w, 404, "no blob")
			return
		}
		w.Write(b)
	default:
		fail(w, 404, "no route")
	}
}

// inject puts a raw envelope in a fleet's queue, bypassing the sender check.
func (r *fakeRelay) inject(to string, e proto.Envelope) {
	r.mu.Lock()
	r.envs[to] = append(r.envs[to], e)
	r.mu.Unlock()
}

func (r *fakeRelay) queued(to string) int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return len(r.envs[to])
}
