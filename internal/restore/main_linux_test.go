package restore

import (
	"os"
	"testing"

	"github.com/ragequitninja/unrest/internal/restic"
)

func TestMain(m *testing.M) {
	restic.Reexec()
	os.Exit(m.Run())
}
