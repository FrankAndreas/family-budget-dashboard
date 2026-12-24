package api_test

import (
	"os"
	"testing"

	"github.com/frankandreas/family-hub/go/pictures"
)

// Receipts are read with libvips, which is started once.
func TestMain(m *testing.M) {
	if err := pictures.Start(); err != nil {
		panic(err)
	}
	os.Exit(m.Run())
}
