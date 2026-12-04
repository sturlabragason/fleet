package threads

import (
	"os"
	"testing"

	"github.com/sturlabragason/fleet/internal/testenv"
)

// TestMain fails the run on a leftover process or a touch of the real home (ADR-83, ADR-280).
func TestMain(m *testing.M) { os.Exit(testenv.Main(m)) }
