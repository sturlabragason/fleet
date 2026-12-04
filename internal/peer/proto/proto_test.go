package proto

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func mustKeys(t *testing.T) *Keys {
	t.Helper()
	k, err := Generate()
	if err != nil {
		t.Fatal(err)
	}
	return k
}

func TestKeysSaveLoadAndID(t *testing.T) {
	p := filepath.Join(t.TempDir(), "peer", "key")
	k, err := LoadOrCreate(p)
	if err != nil {
		t.Fatal(err)
	}
	if st, _ := os.Stat(p); st.Mode().Perm() != 0o600 {
		t.Fatalf("key mode %v", st.Mode().Perm())
	}
	k2, err := LoadOrCreate(p)
	if err != nil {
		t.Fatal(err)
	}
	if k.ID() != k2.ID() || k.BoxPub() != k2.BoxPub() {
		t.Fatal("reload changed the keys")
	}
	if len(k.ID()) != 52 || strings.ToLower(k.ID()) != k.ID() {
		t.Fatalf("id %q", k.ID())
	}
	if _, err := ParseID(k.ID()); err != nil {
		t.Fatal(err)
	}
	if _, err := ParseID(strings.ToUpper(k.ID())); err == nil {
		t.Fatal("upper-case spelling of an id parsed")
	}
	if err := k.Save(p); err == nil {
		t.Fatal("Save overwrote an existing key")
	}
	fp := Fingerprint(k.ID(), k.BoxPub())
	if len(fp) != 19 || fp != Fingerprint(k2.ID(), k2.BoxPub()) {
		t.Fatalf("fingerprint %q", fp)
	}
}

func TestSealOpenRoundTrip(t *testing.T) {
	a, b := mustKeys(t), mustKeys(t)
	body := Body{Parts: []Part{{Text: "hello"}, {File: &FilePart{Name: "x.png", Size: 3, SHA256: "s", Blob: "b", Key: "k"}}}}
	env, err := Seal(a, b.ID(), b.BoxPub(), Header{Seq: 1, Thread: "t1"}, body)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(env.Body, "hello") {
		t.Fatal("body not encrypted")
	}
	got, err := Open(b, env)
	if err != nil {
		t.Fatal(err)
	}
	if got.Parts[0].Text != "hello" || got.Parts[1].File.Name != "x.png" {
		t.Fatalf("got %+v", got)
	}
	if _, err := Open(a, env); err == nil {
		t.Fatal("opened an envelope addressed to someone else")
	}
}

func TestTamperingIsRefused(t *testing.T) {
	a, b, c := mustKeys(t), mustKeys(t), mustKeys(t)
	seal := func() *Envelope {
		e, err := Seal(a, b.ID(), b.BoxPub(), Header{Seq: 1}, Body{Parts: []Part{{Text: "hi"}}})
		if err != nil {
			t.Fatal(err)
		}
		return e
	}
	cases := map[string]func(e *Envelope){
		"seq":    func(e *Envelope) { e.Seq = 2 },
		"thread": func(e *Envelope) { e.Thread = "x" },
		"from":   func(e *Envelope) { e.From = c.ID() },
		"body":   func(e *Envelope) { e.Body = e.Body[:len(e.Body)-2] + "AA" },
		"kind":   func(e *Envelope) { e.Kind = KindPair },
	}
	for name, mut := range cases {
		e := seal()
		mut(e)
		if _, err := Open(b, e); err == nil {
			t.Errorf("%s: tampered envelope opened", name)
		}
	}
	// A re-signed header with someone else's body must not decrypt either:
	// the header is bound into the HPKE info.
	e1, e2 := seal(), seal()
	e1.Body = e2.Body
	if _, err := Open(b, e1); err == nil {
		t.Error("swapped body opened")
	}
}

func TestExpiryAndSkew(t *testing.T) {
	a, b := mustKeys(t), mustKeys(t)
	defer func() { Now = time.Now }()
	e, _ := Seal(a, b.ID(), b.BoxPub(), Header{}, Body{})
	Now = func() time.Time { return time.Now().Add(TTL + time.Hour) }
	if err := e.Verify(); err == nil {
		t.Fatal("expired envelope verified")
	}
	Now = func() time.Time { return time.Now().Add(-time.Hour) }
	if err := e.Verify(); err == nil {
		t.Fatal("envelope from the future verified")
	}
}

func TestSizeLimit(t *testing.T) {
	a, b := mustKeys(t), mustKeys(t)
	_, err := Seal(a, b.ID(), b.BoxPub(), Header{}, Body{Parts: []Part{{Text: strings.Repeat("x", MaxEnvelope)}}})
	if err == nil {
		t.Fatal("oversized envelope sealed")
	}
}

func TestBlobRoundTrip(t *testing.T) {
	plain := []byte("file bytes")
	ct, id, key, err := SealBlob(plain)
	if err != nil {
		t.Fatal(err)
	}
	got, err := OpenBlob(ct, id, key)
	if err != nil || !bytes.Equal(got, plain) {
		t.Fatalf("got %q, %v", got, err)
	}
	ct[len(ct)-1] ^= 1
	if _, err := OpenBlob(ct, id, key); err == nil {
		t.Fatal("tampered blob opened")
	}
	if _, err := OpenBlob(ct, BlobID(ct), key); err == nil {
		t.Fatal("tampered blob with matching id decrypted")
	}
}

func TestInviteAndPairProof(t *testing.T) {
	a, b := mustKeys(t), mustKeys(t)
	inv, err := NewInvite(a, "https://relay.example/", []string{"fleet"}, "sturla")
	if err != nil {
		t.Fatal(err)
	}
	got, err := ParseInvite(" " + inv.Encode() + "\n")
	if err != nil {
		t.Fatal(err)
	}
	if got.Relay != "https://relay.example" || got.ID != a.ID() || got.Scope[0] != "fleet" {
		t.Fatalf("got %+v", got)
	}
	proof := PairProof(got.Secret, b.ID(), b.BoxPub())
	if !CheckPairProof(inv.Secret, b.ID(), b.BoxPub(), proof) {
		t.Fatal("proof refused")
	}
	if CheckPairProof(inv.Secret, a.ID(), b.BoxPub(), proof) {
		t.Fatal("proof accepted for another id")
	}
	if RelayTicket(inv.Secret) == inv.Secret || TicketHash(RelayTicket(inv.Secret)) == RelayTicket(inv.Secret) {
		t.Fatal("ticket leaks the secret")
	}
	defer func() { Now = time.Now }()
	Now = func() time.Time { return time.Now().Add(InviteTTL + time.Minute) }
	if _, err := ParseInvite(inv.Encode()); err == nil {
		t.Fatal("expired invite parsed")
	}
	if _, err := ParseInvite("fleet-invite1:garbage"); err == nil {
		t.Fatal("garbage parsed")
	}
}

func TestReplay(t *testing.T) {
	a, b := mustKeys(t), mustKeys(t)
	var r Replay
	e, _ := Seal(a, b.ID(), b.BoxPub(), Header{Seq: 5000}, Body{})
	if err := r.Accept(e); err != nil {
		t.Fatal(err)
	}
	if err := r.Accept(e); err == nil {
		t.Fatal("replay accepted")
	}
	old, _ := Seal(a, b.ID(), b.BoxPub(), Header{Seq: 10}, Body{})
	if err := r.Accept(old); err == nil {
		t.Fatal("seq far behind accepted")
	}
	short, _ := Seal(a, b.ID(), b.BoxPub(), Header{Seq: 5001, Exp: time.Now().Unix() + 60}, Body{})
	if err := r.Accept(short); err != nil {
		t.Fatal(err)
	}
	defer func() { Now = time.Now }()
	Now = func() time.Time { return time.Now().Add(time.Hour) }
	r.Prune()
	if _, ok := r.Seen[short.ID]; !ok {
		t.Fatal("a short sender expiry let the id be forgotten early")
	}
	Now = time.Now
	late, _ := Seal(a, b.ID(), b.BoxPub(), Header{Seq: 4999}, Body{})
	if err := r.Accept(late); err != nil {
		t.Fatalf("reordered envelope refused: %v", err)
	}
}

func TestRequestSignature(t *testing.T) {
	a := mustKeys(t)
	body := []byte(`{"ids":["x"]}`)
	h := SignRequest(a, "POST", PathAck, body)
	id, err := VerifyRequest(h, "POST", PathAck, body)
	if err != nil || id != a.ID() {
		t.Fatalf("id %q err %v", id, err)
	}
	for name, try := range map[string]func() error{
		"method": func() error { _, err := VerifyRequest(h, "GET", PathAck, body); return err },
		"path":   func() error { _, err := VerifyRequest(h, "POST", PathEnv, body); return err },
		"body":   func() error { _, err := VerifyRequest(h, "POST", PathAck, []byte("{}")); return err },
		"none":   func() error { _, err := VerifyRequest("", "POST", PathAck, body); return err },
	} {
		if try() == nil {
			t.Errorf("%s: forged request verified", name)
		}
	}
	defer func() { Now = time.Now }()
	Now = func() time.Time { return time.Now().Add(AuthWindow + time.Minute) }
	if _, err := VerifyRequest(h, "POST", PathAck, body); err == nil {
		t.Fatal("stale request verified")
	}
}
