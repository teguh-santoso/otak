// Package mcp exposes otak v2 over the Model Context Protocol (stdio and
// Streamable HTTP) with 9 flat small-model-friendly tools, resources, and prompts.
package mcp

import (
	"context"
	"encoding/base64"
	"fmt"
	"net/http"
	"strings"
	"time"

	mcp "github.com/modelcontextprotocol/go-sdk/mcp"

	"otak/internal/brain"
	"otak/internal/contextpack"
	"otak/internal/search"
	"otak/internal/store"
)

// NewServer builds the MCP v2 server with tools, resources, and prompts.
func NewServer(b *brain.Brain, version string) *mcp.Server {
	server := mcp.NewServer(&mcp.Implementation{Name: "otak", Version: version}, nil)

	// --- TOOLS (9 flat, compact schemas optimized for small models) ---

	mcp.AddTool(server, &mcp.Tool{
		Name:        "brain_context",
		Description: "Ambil paket konteks siap pakai (L0 pinned + handoff + memori relevan + outline catatan) sesuai batas token. Panggil sebelum menjawab pertanyaan tentang proyek/preferensi/riwayat.",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, args contextArgs) (*mcp.CallToolResult, any, error) {
		out := b.Context(ctx, contextpack.PackOpts{
			Task:         args.Task,
			Scope:        args.Scope,
			BudgetTokens: args.BudgetTokens,
		})
		return ok(out), nil, nil
	})

	mcp.AddTool(server, &mcp.Tool{
		Name:        "brain_search",
		Description: "Cari di memori atomik dan catatan Markdown (hybrid FTS5 + stemmer ID/EN + fuzzy + vektor). Default compact 1 baris per hasil.",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, args searchArgs) (*mcp.CallToolResult, any, error) {
		res := b.Search(ctx, search.Query{
			Text:      args.Query,
			Scope:     args.Scope,
			Kind:      args.Kind,
			OnlyAtoms: args.Only == "atoms",
			OnlyNotes: args.Only == "notes",
			Entity:    args.Entity,
			Tags:      args.Tags,
			Limit:     args.Limit,
		})
		var sb strings.Builder
		for _, n := range res.Notes {
			sb.WriteString("note: " + n + "\n")
		}
		if len(res.Hits) == 0 {
			sb.WriteString("tidak ada hasil")
			return ok(sb.String()), nil, nil
		}
		for i, h := range res.Hits {
			it := h.Item
			tag := it.Kind
			if it.Path != "" {
				tag += ":" + it.Path
			}
			sec := ""
			if h.BestSection != "" {
				sec = " @" + h.BestSection
			}
			fmt.Fprintf(&sb, "%d. [%s] %s%s | %s :: %s\n",
				i+1, it.ID, tag, sec, oneLine(it.Title), oneLine(h.Snippet))
		}
		return ok(strings.TrimRight(sb.String(), "\n")), nil, nil
	})

	mcp.AddTool(server, &mcp.Tool{
		Name:        "brain_read",
		Description: "Baca 1 memori atomik, atau outline/section tertentu dari catatan Markdown panjang (section='outline', nama heading, atau 'full').",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, args readArgs) (*mcp.CallToolResult, any, error) {
		out, it, err := b.ReadSection(args.Ref, args.Section)
		if err != nil {
			return nil, nil, err
		}
		res := &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: out}}}
		if args.WithImage && it != nil && it.SHA256 != "" {
			if data, info, err := b.Store().ReadBlob(it.SHA256); err == nil {
				res.Content = append(res.Content, &mcp.ImageContent{Data: data, MIMEType: info.MIME})
			}
		}
		return res, nil, nil
	})

	mcp.AddTool(server, &mcp.Tool{
		Name:        "brain_write",
		Description: "Simpan 1 memori atomik (fact, decision, preferensi, episode, skill, asset). Wajib ringkas. Otomatis cek duplikat & konflik.",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, args writeArgs) (*mcp.CallToolResult, any, error) {
		it := &store.Item{
			Kind:       args.Kind,
			Scope:      args.Scope,
			Entity:     args.Entity,
			Title:      args.Title,
			Body:       args.Body,
			Tags:       args.Tags,
			Links:      args.Links,
			Lang:       args.Lang,
			Importance: args.Importance,
			Pinned:     args.Pinned,
			Source:     args.Source,
			SourceRef:  args.SourceRef,
			Caption:    args.Caption,
			OCR:        args.OCR,
		}
		if args.DataBase64 != "" {
			data, err := base64.StdEncoding.DecodeString(args.DataBase64)
			if err != nil {
				return nil, nil, fmt.Errorf("data_base64 tidak valid: %v", err)
			}
			m := args.MIME
			if m == "" {
				m = "image/png"
			}
			sha, err := b.Store().PutBlob("", it.Title, m, it.Caption, data)
			if err != nil {
				return nil, nil, err
			}
			it.MIME = m
			it.SHA256 = sha
		}
		res, err := b.WriteAtom(ctx, it, args.Force)
		if err != nil {
			return nil, nil, err
		}
		if res.DupBlocked {
			return ok(strings.Join(res.Notes, "\n")), nil, nil
		}
		return ok(writeOK(res)), nil, nil
	})

	mcp.AddTool(server, &mcp.Tool{
		Name:        "brain_update",
		Description: "Perbarui memori atomik lama dengan versi baru (append-only lineage).",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, args updateArgs) (*mcp.CallToolResult, any, error) {
		res, err := b.UpdateAtom(ctx, args.ID, func(it *store.Item) {
			if args.Kind != "" {
				it.Kind = args.Kind
			}
			if args.Scope != "" {
				it.Scope = args.Scope
			}
			if args.Entity != "" {
				it.Entity = args.Entity
			}
			if args.Title != "" {
				it.Title = args.Title
			}
			if args.Body != "" {
				it.Body = args.Body
			}
			if len(args.Tags) > 0 {
				it.Tags = args.Tags
			}
			if args.Importance > 0 {
				it.Importance = args.Importance
			}
			if args.Pinned != nil {
				it.Pinned = *args.Pinned
			}
			if args.SourceRef != "" {
				it.SourceRef = args.SourceRef
			}
		})
		if err != nil {
			return nil, nil, err
		}
		return ok(writeOK(res)), nil, nil
	})

	mcp.AddTool(server, &mcp.Tool{
		Name:        "brain_forget",
		Description: "Hapus logis (tombstone aman sinkronisasi multi-device) untuk atom atau catatan.",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, args forgetArgs) (*mcp.CallToolResult, any, error) {
		if err := b.Forget(args.ID, args.Reason); err != nil {
			return nil, nil, err
		}
		return ok("OK dihapus: " + args.ID), nil, nil
	})

	mcp.AddTool(server, &mcp.Tool{
		Name:        "brain_handoff",
		Description: "Simpan atau baca checkpoint sesi kerja agar Hermes di perangkat lain bisa melanjutkan tanpa membaca ulang transkrip.",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, args handoffArgs) (*mcp.CallToolResult, any, error) {
		if strings.TrimSpace(args.Goal) == "" {
			ho, found := b.Store().LatestHandoff(args.Scope)
			if !found {
				return ok("belum ada handoff"), nil, nil
			}
			return ok(fmt.Sprintf("HANDOFF @%s (%s)\ngoal: %s\ndone: %s\nnext: %s\nblockers: %s",
				ho.DeviceID, time.Unix(ho.CreatedAt, 0).UTC().Format("2006-01-02 15:04"),
				ho.Goal, ho.Done, ho.NextStep, ho.Blockers)), nil, nil
		}
		ho := &store.Handoff{
			Scope:    args.Scope,
			Goal:     args.Goal,
			Done:     args.Done,
			NextStep: args.NextStep,
			Blockers: args.Blockers,
			Refs:     args.Refs,
		}
		if err := b.Store().PutHandoff(ho); err != nil {
			return nil, nil, err
		}
		return ok(fmt.Sprintf("OK handoff id=%s @%s", ho.ID, ho.DeviceID)), nil, nil
	})

	mcp.AddTool(server, &mcp.Tool{
		Name:        "note_write",
		Description: "Buat, ganti, atau append catatan Markdown panjang (mendukung [[wikilinks]], #tags, checklist, dan daily note).",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, args noteWriteArgs) (*mcp.CallToolResult, any, error) {
		res, err := b.WriteNote(ctx, args.Path, args.Title, args.Body, args.Kind, args.Append, args.Tags)
		if err != nil {
			return nil, nil, err
		}
		return ok(fmt.Sprintf("OK note id=%s path=%s", res.ID, res.Path)), nil, nil
	})

	mcp.AddTool(server, &mcp.Tool{
		Name:        "brain_status",
		Description: "Cek kesehatan vault, jumlah catatan/memori, konflik sync, device_id, dan status embedding.",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, _ struct{}) (*mcp.CallToolResult, any, error) {
		return ok(statusText(b)), nil, nil
	})

	// --- RESOURCES ---
	server.AddResource(&mcp.Resource{
		URI:         "otak://briefing",
		Name:        "briefing",
		Description: "Ringkasan memori inti & handoff terbaru (siap masuk system prompt).",
		MIMEType:    "text/plain",
	}, func(ctx context.Context, req *mcp.ReadResourceRequest) (*mcp.ReadResourceResult, error) {
		return &mcp.ReadResourceResult{
			Contents: []*mcp.ResourceContents{{
				URI:      req.Params.URI,
				MIMEType: "text/plain",
				Text:     b.Briefing(contextpack.PackOpts{BudgetTokens: contextpack.BudgetSmall}),
			}},
		}, nil
	})

	server.AddResource(&mcp.Resource{
		URI:         "otak://daily/today",
		Name:        "daily_today",
		Description: "Catatan harian hari ini.",
		MIMEType:    "text/markdown",
	}, func(ctx context.Context, req *mcp.ReadResourceRequest) (*mcp.ReadResourceResult, error) {
		it, err := b.GetOrCreateDaily(ctx, "")
		if err != nil {
			return nil, err
		}
		return &mcp.ReadResourceResult{
			Contents: []*mcp.ResourceContents{{
				URI:      req.Params.URI,
				MIMEType: "text/markdown",
				Text:     it.Body,
			}},
		}, nil
	})

	server.AddResource(&mcp.Resource{
		URI:         "otak://status",
		Name:        "status",
		Description: "Statistik dan status sinkronisasi otak.",
		MIMEType:    "text/plain",
	}, func(ctx context.Context, req *mcp.ReadResourceRequest) (*mcp.ReadResourceResult, error) {
		return &mcp.ReadResourceResult{
			Contents: []*mcp.ResourceContents{{
				URI:      req.Params.URI,
				MIMEType: "text/plain",
				Text:     statusText(b),
			}},
		}, nil
	})

	// --- PROMPTS (helps small models stay disciplined) ---
	server.AddPrompt(&mcp.Prompt{
		Name:        "session_start",
		Description: "Alur orientasi hemat token untuk awal sesi.",
	}, func(ctx context.Context, req *mcp.GetPromptRequest) (*mcp.GetPromptResult, error) {
		return &mcp.GetPromptResult{
			Description: "Orientasi sesi dengan otak",
			Messages: []*mcp.PromptMessage{{
				Role: "user",
				Content: &mcp.TextContent{
					Text: "Sebelum mulai bekerja:\n1. Panggil brain_context(task='<ringkasan tugas>') untuk mengambil memori inti, handoff, dan catatan relevan.\n2. Bila butuh isi catatan panjang, panggil brain_read(ref, section='outline') lalu baca section yang diperlukan saja.\n3. Di akhir sesi atau saat berpindah perangkat, panggil brain_handoff agar perangkat lain bisa lanjut.",
				},
			}},
		}, nil
	})

	server.AddPrompt(&mcp.Prompt{
		Name:        "distill_note_to_memory",
		Description: "Ekstrak fakta/keputusan atomik dari catatan panjang.",
	}, func(ctx context.Context, req *mcp.GetPromptRequest) (*mcp.GetPromptResult, error) {
		ref := req.Params.Arguments["ref"]
		return &mcp.GetPromptResult{
			Description: "Ekstrak memori atomik dari catatan",
			Messages: []*mcp.PromptMessage{{
				Role: "user",
				Content: &mcp.TextContent{
					Text: fmt.Sprintf("Baca catatan %q dengan brain_read(ref=%q, section='full'). Ekstrak maksimal 5 fakta atau keputusan paling penting menjadi 1 kalimat ringkas per item, lalu simpan masing-masing dengan brain_write(kind='fact'|'decision'|'preferensi', source_ref=%q).", ref, ref, ref),
				},
			}},
		}, nil
	})

	return server
}

// Serve runs the MCP server over stdio.
func Serve(ctx context.Context, b *brain.Brain, version string) error {
	return NewServer(b, version).Run(ctx, &mcp.StdioTransport{})
}

// HTTPHandler returns a Streamable HTTP MCP handler for `otak hub`.
func HTTPHandler(b *brain.Brain, version string) http.Handler {
	srv := NewServer(b, version)
	return mcp.NewStreamableHTTPHandler(func(_ *http.Request) *mcp.Server {
		return srv
	}, nil)
}

type contextArgs struct {
	Task         string `json:"task,omitempty" jsonschema:"ringkasan pertanyaan atau tugas saat ini"`
	Scope        string `json:"scope,omitempty" jsonschema:"filter scope (shared, hermes, device:...)"`
	BudgetTokens int    `json:"budget_tokens,omitempty" jsonschema:"batas estimasi token (default 1200)"`
}

type searchArgs struct {
	Query  string   `json:"query" jsonschema:"kata kunci atau pertanyaan"`
	Only   string   `json:"only,omitempty" jsonschema:"filter: atoms atau notes"`
	Scope  string   `json:"scope,omitempty" jsonschema:"filter scope"`
	Kind   string   `json:"kind,omitempty" jsonschema:"filter kind (fact, decision, note, daily, ...)"`
	Entity string   `json:"entity,omitempty" jsonschema:"filter entity"`
	Tags   []string `json:"tags,omitempty" jsonschema:"filter tag"`
	Limit  int      `json:"limit,omitempty" jsonschema:"maks hasil (default 5)"`
}

type readArgs struct {
	Ref       string `json:"ref" jsonschema:"id, path (mis. kerja/spec.md), atau judul catatan"`
	Section   string `json:"section,omitempty" jsonschema:"outline, nama heading, atau full"`
	WithImage bool   `json:"with_image,omitempty" jsonschema:"true untuk menyertakan blob gambar"`
}

type writeArgs struct {
	Kind       string   `json:"kind" jsonschema:"fact, decision, preferensi, episode, skill, asset"`
	Title      string   `json:"title" jsonschema:"judul singkat satu baris"`
	Body       string   `json:"body" jsonschema:"1-3 kalimat ringkas tanpa kata ganti ambigu"`
	Scope      string   `json:"scope,omitempty" jsonschema:"default shared"`
	Entity     string   `json:"entity,omitempty" jsonschema:"entitas terkait mis. proyek:otak"`
	Tags       []string `json:"tags,omitempty" jsonschema:"maks 8 tag"`
	Links      []string `json:"links,omitempty" jsonschema:"id item terkait"`
	Lang       string   `json:"lang,omitempty" jsonschema:"id atau en"`
	Importance int      `json:"importance,omitempty" jsonschema:"tingkat kepentingan: 1 biasa, 2 penting, 3 inti"`
	Pinned     bool     `json:"pinned,omitempty" jsonschema:"true agar selalu muncul di briefing"`
	Source     string   `json:"source,omitempty" jsonschema:"asal sesi/agen"`
	SourceRef  string   `json:"source_ref,omitempty" jsonschema:"id atau path catatan sumber"`
	Caption    string   `json:"caption,omitempty" jsonschema:"wajib untuk kind=asset"`
	OCR        string   `json:"ocr,omitempty" jsonschema:"teks OCR untuk asset"`
	MIME       string   `json:"mime,omitempty" jsonschema:"mime gambar"`
	DataBase64 string   `json:"data_base64,omitempty" jsonschema:"isi file base64"`
	Force      bool     `json:"force,omitempty" jsonschema:"true untuk lewati pencegahan duplikat"`
}

type updateArgs struct {
	ID         string   `json:"id" jsonschema:"id atom yang diperbarui"`
	Kind       string   `json:"kind,omitempty"`
	Scope      string   `json:"scope,omitempty"`
	Entity     string   `json:"entity,omitempty"`
	Title      string   `json:"title,omitempty"`
	Body       string   `json:"body,omitempty"`
	Tags       []string `json:"tags,omitempty"`
	Importance int      `json:"importance,omitempty"`
	Pinned     *bool    `json:"pinned,omitempty"`
	SourceRef  string   `json:"source_ref,omitempty"`
}

type forgetArgs struct {
	ID     string `json:"id" jsonschema:"id item yang dihapus"`
	Reason string `json:"reason,omitempty"`
}

type handoffArgs struct {
	Scope    string   `json:"scope,omitempty"`
	Goal     string   `json:"goal,omitempty" jsonschema:"kosongkan untuk membaca handoff terakhir"`
	Done     string   `json:"done,omitempty"`
	NextStep string   `json:"next_step,omitempty"`
	Blockers string   `json:"blockers,omitempty"`
	Refs     []string `json:"refs,omitempty"`
}

type noteWriteArgs struct {
	Path   string   `json:"path,omitempty" jsonschema:"path virtual mis. proyek/otak.md"`
	Title  string   `json:"title,omitempty" jsonschema:"judul catatan"`
	Body   string   `json:"body" jsonschema:"isi Markdown"`
	Kind   string   `json:"kind,omitempty" jsonschema:"note, daily, doc, journal"`
	Append bool     `json:"append,omitempty" jsonschema:"true untuk menambahkan ke akhir catatan"`
	Tags   []string `json:"tags,omitempty"`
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

func statusText(b *brain.Brain) string {
	st := b.Status()
	var sb strings.Builder
	fmt.Fprintf(&sb, "file: %s\nvault_id: %s\ndevice_id: %s\n", st.Path, st.Meta.VaultID, st.Meta.DeviceID)
	fmt.Fprintf(&sb, "notes: %d · atoms: %d · chunks: %d · links: %d · tasks_open: %d\n",
		st.Notes, st.Atoms, st.Chunks, st.Links, st.TasksOpen)
	fmt.Fprintf(&sb, "blobs: %d (%dB) · vectors: %d · events: %d · conflicts_open: %d\n",
		st.Blobs, st.BlobBytes, st.Vectors, st.Events, st.ConflictsOpen)
	if st.Embedder != "" {
		fmt.Fprintf(&sb, "embedding: %s\n", st.Embedder)
	} else {
		sb.WriteString("embedding: lexical (FTS5+stemmer+fuzzy)\n")
	}
	for _, w := range st.Warnings {
		fmt.Fprintf(&sb, "warning: %s\n", w)
	}
	return strings.TrimRight(sb.String(), "\n")
}

func oneLine(s string) string {
	return strings.TrimSpace(strings.ReplaceAll(s, "\n", " "))
}
