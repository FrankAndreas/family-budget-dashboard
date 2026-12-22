package api

// export_api.py's route: the ZIP for analysis.

import (
	"bytes"
	"context"
	"net/http"
	"strconv"

	"github.com/danielgtaylor/huma/v2"

	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/auth"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/db"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/db/q"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/export"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/memtrim"
)

func (s *server) exportRoutes() {
	huma.Register(s.api, s.loggedIn("export_analysis", http.MethodGet, "/api/v1/export/analysis.zip"), s.exportAnalysis)
}

func (s *server) exportAnalysis(ctx context.Context, _ *struct{}) (*huma.StreamResponse, error) {
	today := s.today()
	var files []export.File
	err := db.InTx(ctx, s.DB, func(tx *q.Queries) (err error) {
		files, err = export.Build(ctx, tx, auth.From(ctx), today)
		return err
	})
	if err != nil {
		return nil, err
	}
	// After the transaction, so a slow download holds nothing; only the compressed ZIP is kept in memory, and a fault is
	// still a 500
	var archive bytes.Buffer
	defer memtrim.Soon()
	if err := export.Write(&archive, files, s.Now()); err != nil {
		return nil, err
	}
	return &huma.StreamResponse{Body: func(ctx huma.Context) {
		ctx.SetHeader("Content-Type", "application/zip")
		ctx.SetHeader("Content-Disposition", `attachment; filename="budget-analysis-`+today.Format(day)+`.zip"`)
		ctx.SetHeader("Content-Length", strconv.Itoa(archive.Len()))
		// A client that hung up is no fault
		_, _ = ctx.BodyWriter().Write(archive.Bytes())
	}}, nil
}
