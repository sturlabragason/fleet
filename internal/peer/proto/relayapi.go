package proto

import (
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"
)

// Relay HTTP API, version 1. Every request except GET /v1/healthz carries
// AuthHeader, signed by the calling fleet's key (SignRequest). Bodies are JSON
// unless noted.
//
//	POST /v1/invite   InviteReq        inviter leaves a ticket hash      -> 204
//	POST /v1/register RegisterReq      joiner redeems the ticket; the    -> 204
//	                                   caller's id (from the auth header)
//	                                   becomes a registered fleet
//	POST /v1/env      Envelope         From must equal the caller; To    -> 202
//	                                   must be registered; <= MaxEnvelope
//	GET  /v1/env?wait=25               long-poll, envelopes To the caller -> PollResp
//	POST /v1/ack      AckReq           delete delivered envelopes        -> 204
//	PUT  /v1/blob/<id> raw ciphertext  id = hex SHA-256 of the body,      -> 204
//	                                   <= MaxBlob, counts to the caller's
//	                                   MaxPerFleet quota
//	GET  /v1/blob/<id>                 raw ciphertext, any registered caller
//	GET  /v1/healthz                   no auth                           -> "ok"
//
// Errors are a non-2xx status with ErrorResp. Unregistered callers get 403,
// over-quota 507, too large 413. Envelopes and blobs are dropped after TTL.
const (
	PathInvite   = "/v1/invite"
	PathRegister = "/v1/register"
	PathEnv      = "/v1/env"
	PathAck      = "/v1/ack"
	PathBlob     = "/v1/blob/" // + id
	PathHealth   = "/v1/healthz"
	AuthHeader   = "Authorization"
	MaxPollWait  = 25 * time.Second
	MaxPollBatch = 50
)

type InviteReq struct {
	TicketHash string `json:"ticket_hash"`
	Exp        int64  `json:"exp"`
	// Rotate marks the ticket for the caller's own new key (fleet peer
	// rotate): its redeemer takes the caller's place on the relay.
	Rotate bool `json:"rotate,omitempty"`
}

type RegisterReq struct {
	Ticket string `json:"ticket"`
}

type PollResp struct {
	Envs []Envelope `json:"envs"`
}

type AckReq struct {
	IDs []string `json:"ids"`
}

type ErrorResp struct {
	Error string `json:"error"`
}

// AuthWindow is how old (or how far ahead) a signed request may be.
const AuthWindow = 2 * time.Minute

func requestBytes(method, path string, ts int64, body []byte) []byte {
	sum := sha256.Sum256(body)
	return []byte(fmt.Sprintf("fleet-relay-v1\n%s\n%s\n%d\n%s", method, path, ts, hex.EncodeToString(sum[:])))
}

// SignRequest returns the AuthHeader value for a request. path is the URL
// path without the query; body is the exact request body (nil for none).
func SignRequest(k *Keys, method, path string, body []byte) string {
	ts := Now().Unix()
	sig := ed25519.Sign(k.Sign, requestBytes(method, path, ts, body))
	return fmt.Sprintf("Fleet id=%s,ts=%d,sig=%s", k.ID(), ts, b64.EncodeToString(sig))
}

// VerifyRequest checks an AuthHeader value and returns the caller's fleet ID.
func VerifyRequest(header, method, path string, body []byte) (string, error) {
	rest, ok := strings.CutPrefix(header, "Fleet ")
	if !ok {
		return "", errors.New("missing fleet signature")
	}
	f := map[string]string{}
	for kv := range strings.SplitSeq(rest, ",") {
		k, v, _ := strings.Cut(strings.TrimSpace(kv), "=")
		f[k] = v
	}
	pub, err := ParseID(f["id"])
	if err != nil {
		return "", err
	}
	ts, err := strconv.ParseInt(f["ts"], 10, 64)
	if err != nil {
		return "", errors.New("bad timestamp")
	}
	if d := time.Duration(Now().Unix()-ts) * time.Second; d > AuthWindow || d < -AuthWindow {
		return "", errors.New("request timestamp outside the window")
	}
	sig, err := b64.DecodeString(f["sig"])
	if err != nil || !ed25519.Verify(pub, requestBytes(method, path, ts, body), sig) {
		return "", errors.New("request signature does not verify")
	}
	return f["id"], nil
}
