// Package mcp exposes the brain over the Model Context Protocol so that
// OpenClaw, Hermes, PicoClaw, ZeroClaw and any MCP client can use it.
package mcp

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"strings"
	"time"

	mcp "github.com/modelcontextprotocol/go-sdk/mcp"

	"otak/internal/brain"
	"otak/internal/format"
	"otak/internal/search"
)

// NewServer builds the MCP server exposing the seven brain_* tools.
func NewServer(b *brain.Brain, version string) *mcp.Server {
	server := mcp.NewServer(&mcp.Implementation{Name: "otak", Version: version}, nil)

	mcp.AddTool(server, &mcp.Tool{
		Name:        "brain_briefing",
		Description: "Ringkasan memori inti yang sudah dikemas (≤8KB). Panggil di awal sesi untuk orientasi.",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, args briefingArgs) (*mcp.CallToolResult, any, error) {
		opts := brain.BriefingOpts{MaxItems: args.Limit, Scope: args.Scope}
		if args.Budget > 0 {
			opts.MaxBytes = args.Budget
		}
		return ok(b.Briefing(opts)), nil, nil
	})

	mcp.AddTool(server, &mcp.Tool{
		Name:        "brain_search",
		Description: "Cari memori. Kembalikan 1 baris per hasil: [id] type scope tanggal judul :: isi.",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, args searchArgs) (*mcp.CallToolResult, any, error) {
		if strings.TrimSpace(args.Query) == "" && args.Scope == "" && args.Type == "" {
			return nil, nil, fmt.Errorf("isi query, atau filter scope/type")
		}
		hits, notes := b.Search(ctx, search.Query{
			Text:  args.Query,
			Scope: args.Scope,
			Type:  args.Type,
			Tags:  args.Tags,
			Limit: args.Limit,
		})
		var sb strings.Builder
		for _, n := range notes {
			sb.WriteString("note: " + n + "\n")
		}
		if len(hits) == 0 {
			sb.WriteString("tidak ada hasil")
			return ok(sb.String()), nil, nil
		}
		for i, h := range hits {
			r := h.Record
			scope := r.Scope
			date := time.Unix(r.Created, 0).UTC().Format("2006-01-02")
			fmt.Fprintf(&sb, "%d. [%s] %s %s %s | %s :: %s\n",
				i+1, r.ID, r.Type, scope, date, oneLine(r.Title), oneLine(r.Body))
		}
		return ok(strings.TrimRight(sb.String(), "\n")), nil, nil
	})

	mcp.AddTool(server, &mcp.Tool{
		Name:        "brain_get",
		Description: "Baca satu memori lengkap berdasarkan id. Set with_image=true untuk mengambil isi gambar asset.",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, args getArgs) (*mcp.CallToolResult, any, error) {
		r, okRec := b.Get(args.ID)
		if !okRec {
			return nil, nil, fmt.Errorf("id %q tidak ditemukan", args.ID)
		}
		out := brain.FormatRecord(r)
		res := &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: out}}}
		if args.WithImage && r.Type == format.TypeAsset && r.SHA256 != "" {
			if data, mime, err := b.ReadImage(r.ID); err == nil {
				res.Content = append(res.Content, &mcp.ImageContent{Data: data, MIMEType: mime})
			}
		}
		return res, nil, nil
	})

	mcp.AddTool(server, &mcp.Tool{
		Name:        "brain_write",
		Description: "Simpan satu memori baru (satu fakta atomer). Wajib: type, scope, title, body. asset juga butuh caption.",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, args writeArgs) (*mcp.CallToolResult, any, error) {
		rec := &format.Record{
			ID: args.ID, Type: args.Type, Scope: args.Scope,
			Title: args.Title, Body: args.Body, Tags: args.Tags,
			Lang: args.Lang, Source: args.Source,
			Caption: args.Caption, OCR: args.OCR,
		}
		if rec.Scope == "" {
			rec.Scope = "shared"
		}
		if args.DataBase64 != "" {
			data, err := base64.StdEncoding.DecodeString(args.DataBase64)
			if err != nil {
				return nil, nil, fmt.Errorf("data_base64 tidak valid: %v", err)
			}
			if len(data) > format.MaxBlobSize {
				return nil, nil, fmt.Errorf("gambar terlalu besar: %d>%d byte", len(data), format.MaxBlobSize)
			}
			mime := format.GuessMIMECode(args.MIME)
			rec.MIME = format.MIMEType(mime)
			// sha256 is filled after the record exists (PutImage), except we need
			// it before validation: compute it here and store after Add.
			rec.SHA256 = sha256Hex(data)
			res, err := b.Write(ctx, rec)
			if err != nil {
				return nil, nil, err
			}
			if _, err := b.PutImage(res.ID, mime, data); err != nil {
				return nil, nil, err
			}
			return ok(writeOK(res)), nil, nil
		}
		res, err := b.Write(ctx, rec)
		if err != nil {
			return nil, nil, err
		}
		return ok(writeOK(res)), nil, nil
	})

	mcp.AddTool(server, &mcp.Tool{
		Name:        "brain_update",
		Description: "Ganti isi memori lama dengan versi baru (id lama tetap ada sebagai riwayat).",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, args updateArgs) (*mcp.CallToolResult, any, error) {
		res, err := b.Update(ctx, args.ID, func(r *format.Record) {
			if args.Type != "" {
				r.Type = args.Type
			}
			if args.Scope != "" {
				r.Scope = args.Scope
			}
			if args.Title != "" {
				r.Title = args.Title
			}
			if args.Body != "" {
				r.Body = args.Body
			}
			if args.Caption != "" {
				r.Caption = args.Caption
			}
			if len(args.Tags) > 0 {
				r.Tags = args.Tags
			}
			if args.Source != "" {
				r.Source = args.Source
			}
		})
		if err != nil {
			return nil, nil, err
		}
		return ok(writeOK(res)), nil, nil
	})

	mcp.AddTool(server, &mcp.Tool{
		Name:        "brain_forget",
		Description: "Hapus satu memori berdasarkan id (logis, bisa diaudit).",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, args forgetArgs) (*mcp.CallToolResult, any, error) {
		if err := b.Forget(args.ID, args.Reason); err != nil {
			return nil, nil, err
		}
		return ok("OK dihapus: " + args.ID), nil, nil
	})

	mcp.AddTool(server, &mcp.Tool{
		Name:        "brain_status",
		Description: "Statistik dan kesehatan otak: jumlah record, provider embedding, peringatan.",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, _ struct{}) (*mcp.CallToolResult, any, error) {
		st := b.Status()
		var sb strings.Builder
		fmt.Fprintf(&sb, "file: %s\n", st.Path)
		fmt.Fprintf(&sb, "format: OTAK1 v%d.%d · size: %s\n",
			st.Header.VersionMajor, st.Header.VersionMinor, humanBytes(st.FileSize))
		fmt.Fprintf(&sb, "record: %d live · tombstone: %d · supersede: %d\n",
			st.Records, st.Tombstones, st.Supersedes)
		fmt.Fprintf(&sb, "index: %d dokumen · vektor: %d · blob: %d (%s)\n",
			st.IndexSize, st.Vectors, st.Blobs, humanBytes(st.BlobBytes))
		fmt.Fprintf(&sb, "embedding: %s\n", orNone(st.Embedder))
		if st.Meta.EmbeddingKey != "" {
			fmt.Fprintf(&sb, "embedding_key: %s\n", st.Meta.EmbeddingKey)
		}
		for _, w := range st.Warnings {
			fmt.Fprintf(&sb, "warning: %s\n", w)
		}
		return ok(strings.TrimRight(sb.String(), "\n")), nil, nil
	})

	return server
}

// Serve runs the MCP server on stdio until ctx is cancelled.
func Serve(ctx context.Context, b *brain.Brain, version string) error {
	return NewServer(b, version).Run(ctx, &mcp.StdioTransport{})
}

type briefingArgs struct {
	Scope  string `json:"scope,omitempty" jsonschema:"filter namespace (shared, hermes, openclaw, ...)"`
	Limit  int    `json:"limit,omitempty" jsonschema:"jumlah memori maksimal, default 40"`
	Budget int    `json:"budget,omitempty" jsonschema:"batas byte output, default 8000"`
}

type searchArgs struct {
	Query string   `json:"query" jsonschema:"kata kunci atau pertanyaan singkat"`
	Scope string   `json:"scope,omitempty" jsonschema:"filter namespace"`
	Type  string   `json:"type,omitempty" jsonschema:"filter tipe: fact, decision, preferensi, episode, skill, asset"`
	Tags  []string `json:"tags,omitempty" jsonschema:"filter tag (cocok salah satu)"`
	Limit int      `json:"limit,omitempty" jsonschema:"jumlah hasil, default 5"`
}

type getArgs struct {
	ID        string `json:"id" jsonschema:"id memori"`
	WithImage bool   `json:"with_image,omitempty" jsonschema:"true untuk menyertakan gambar asset"`
}

type writeArgs struct {
	ID         string   `json:"id,omitempty" jsonschema:"opsional, 6 karakter; kosongkan untuk id otomatis"`
	Type       string   `json:"type" jsonschema:"fact, decision, preferensi, episode, skill, asset"`
	Scope      string   `json:"scope,omitempty" jsonschema:"namespace penulis, default shared"`
	Title      string   `json:"title" jsonschema:"judul singkat satu baris, maks 80 karakter"`
	Body       string   `json:"body" jsonschema:"isi memori 1-3 kalimat, maks 400 karakter"`
	Tags       []string `json:"tags,omitempty" jsonschema:"maks 5 tag"`
	Lang       string   `json:"lang,omitempty" jsonschema:"id atau en"`
	Source     string   `json:"source,omitempty" jsonschema:"asal sesi/agen"`
	Caption    string   `json:"caption,omitempty" jsonschema:"wajib untuk type=asset: teks yang dibaca model"`
	OCR        string   `json:"ocr,omitempty" jsonschema:"teks hasil OCR untuk asset"`
	MIME       string   `json:"mime,omitempty" jsonschema:"mime gambar, mis image/png"`
	DataBase64 string   `json:"data_base64,omitempty" jsonschema:"isi file gambar/base64 untuk asset"`
}

type updateArgs struct {
	ID      string   `json:"id" jsonschema:"id memori yang diganti"`
	Type    string   `json:"type,omitempty" jsonschema:"ganti tipe bila perlu"`
	Scope   string   `json:"scope,omitempty" jsonschema:"ganti namespace bila perlu"`
	Title   string   `json:"title,omitempty" jsonschema:"judul baru"`
	Body    string   `json:"body,omitempty" jsonschema:"isi baru"`
	Caption string   `json:"caption,omitempty" jsonschema:"caption baru untuk asset"`
	Tags    []string `json:"tags,omitempty" jsonschema:"ganti tag"`
	Source  string   `json:"source,omitempty" jsonschema:"asal sesi/agen"`
}

type forgetArgs struct {
	ID     string `json:"id" jsonschema:"id memori yang dihapus"`
	Reason string `json:"reason,omitempty" jsonschema:"alasan singkat"`
}

func ok(s string) *mcp.CallToolResult {
	return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: s}}}
}

func writeOK(res brain.WriteResult) string {
	var sb strings.Builder
	fmt.Fprintf(&sb, "OK id=%s", res.ID)
	if res.VectorKey != "" {
		fmt.Fprintf(&sb, " vector=%s", res.VectorKey)
	}
	for _, n := range res.Notes {
		sb.WriteString("\nnote: " + n)
	}
	return sb.String()
}

func sha256Hex(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

func oneLine(s string) string {
	return strings.TrimSpace(strings.ReplaceAll(s, "\n", " "))
}

func orNone(s string) string {
	if s == "" {
		return "tanpa provider (pencarian kata saja)"
	}
	return s
}

func humanBytes(n int64) string {
	switch {
	case n >= 1<<20:
		return fmt.Sprintf("%.1fMB", float64(n)/(1<<20))
	case n >= 1<<10:
		return fmt.Sprintf("%.1fKB", float64(n)/(1<<10))
	default:
		return fmt.Sprintf("%dB", n)
	}
}
