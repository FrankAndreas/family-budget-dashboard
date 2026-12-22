package api_test

import (
	"os"
	"path/filepath"
	"strconv"
	"time"

	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/apitest"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/attachments"
)

var itoa = strconv.Itoa

// sweep is attachments.sweep, now.
func sweep(w *apitest.World) int {
	w.T.Helper()
	service := attachments.Service{DB: w.DB, Files: attachments.Files{Dir: w.Settings.AttachmentsDir}}
	n, err := service.Sweep(w.T.Context(), time.Now())
	if err != nil {
		w.T.Fatal(err)
	}
	return n
}

// files are the receipt folder's.
func files(w *apitest.World) attachments.Files {
	return attachments.Files{Dir: w.Settings.AttachmentsDir}
}

// writeFile puts a file into the receipt folder (or beside it, with "../"), past the app.
func writeFile(w *apitest.World, name string, data []byte) {
	w.T.Helper()
	path := filepath.Join(w.Settings.AttachmentsDir, name)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		w.T.Fatal(err)
	}
	if err := os.WriteFile(path, data, 0o644); err != nil {
		w.T.Fatal(err)
	}
}
