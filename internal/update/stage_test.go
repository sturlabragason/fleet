package update

import (
	"testing"
)

func TestSumFor(t *testing.T) {
	h := sum("x")
	if got, err := sumFor([]byte(h+" *fleet-linux-arm64\n"), "fleet-linux-arm64"); err != nil || got != h {
		t.Fatalf("binary-mode line: %q %v", got, err)
	}
	if _, err := sumFor([]byte(h+"  fleet-linux-arm64.tar.gz\n"), "fleet-linux-arm64"); err == nil {
		t.Fatal("matched another asset")
	}
}
