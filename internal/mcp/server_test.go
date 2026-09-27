package mcp

import (
	"context"
	"path/filepath"
	"strings"
	"testing"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"otak/internal/brain"
	"otak/internal/store"
)

func setupSession(t *testing.T) *sdk.ClientSession {
	t.Helper()
	path := filepath.Join(t.TempDir(), "data.otak")
	s, err := store.Init(path)
	if err != nil {
		t.Fatal(err)
	}
	s.Close()

	b, err := brain.Open(brain.Options{Path: path, NoEmbedder: true})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { b.Close() })

	ctx := context.Background()
	server := NewServer(b, "test")
	srvTransport, cliTransport := sdk.NewInMemoryTransports()
	srvSession, err := server.Connect(ctx, srvTransport, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { srvSession.Close() })

	client := sdk.NewClient(&sdk.Implementation{Name: "test-client", Version: "0"}, nil)
	sess, err := client.Connect(ctx, cliTransport, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { sess.Close() })
	return sess
}

func call(t *testing.T, sess *sdk.ClientSession, name string, args map[string]any) *sdk.CallToolResult {
	t.Helper()
	res, err := sess.CallTool(context.Background(), &sdk.CallToolParams{Name: name, Arguments: args})
	if err != nil {
		t.Fatalf("%s: RPC error: %v", name, err)
	}
	return res
}

func parseID(t *testing.T, out string) string {
	t.Helper()
	for _, f := range strings.Fields(out) {
		if strings.HasPrefix(f, "id=") {
			return strings.TrimPrefix(f, "id=")
		}
	}
	t.Fatalf("tidak menemukan id= di output: %s", out)
	return ""
}

func textOf(res *sdk.CallToolResult) string {
	var sb strings.Builder
	for _, c := range res.Content {
		if tc, ok := c.(*sdk.TextContent); ok {
			sb.WriteString(tc.Text)
			sb.WriteString("\n")
		}
	}
	return sb.String()
}

func TestMCPSevenToolsAreListed(t *testing.T) {
	sess := setupSession(t)
	list, err := sess.ListTools(context.Background(), &sdk.ListToolsParams{})
	if err != nil {
		t.Fatal(err)
	}
	names := map[string]bool{}
	for _, tool := range list.Tools {
		names[tool.Name] = true
	}
	for _, want := range []string{
		"brain_briefing", "brain_search", "brain_get", "brain_write",
		"brain_update", "brain_forget", "brain_status",
	} {
		if !names[want] {
			t.Errorf("tool %s tidak terdaftar", want)
		}
	}
	if len(names) != 7 {
		t.Errorf("jumlah tool = %d, ingin 7", len(names))
	}
}

func TestMCPWriteSearchGetUpdateForget(t *testing.T) {
	sess := setupSession(t)

	w := call(t, sess, "brain_write", map[string]any{
		"type": "preferensi", "scope": "shared",
		"title": "Suka jawaban singkat",
		"body":  "User ingin respons padat langsung ke inti.",
	})
	if w.IsError {
		t.Fatalf("write gagal: %s", textOf(w))
	}
	id := parseID(t, textOf(w))
	if len(id) != 6 {
		t.Fatalf("id aneh: %q (%s)", id, textOf(w))
	}

	s := call(t, sess, "brain_search", map[string]any{"query": "respons padat"})
	if s.IsError {
		t.Fatalf("search gagal: %s", textOf(s))
	}
	if !strings.Contains(textOf(s), "Suka jawaban singkat") {
		t.Fatalf("hasil tidak ditemukan: %s", textOf(s))
	}

	g := call(t, sess, "brain_get", map[string]any{"id": id})
	if g.IsError || !strings.Contains(textOf(g), "body:") {
		t.Fatalf("get gagal: %s", textOf(g))
	}

	u := call(t, sess, "brain_update", map[string]any{
		"id": id, "body": "User suka jawaban super singkat.",
	})
	if u.IsError {
		t.Fatalf("update gagal: %s", textOf(u))
	}
	if !strings.Contains(textOf(u), "id=") {
		t.Fatalf("update tidak mengembalikan id baru: %s", textOf(u))
	}

	st := call(t, sess, "brain_status", nil)
	if st.IsError || !strings.Contains(textOf(st), "record:") {
		t.Fatalf("status gagal: %s", textOf(st))
	}

	bf := call(t, sess, "brain_briefing", nil)
	if bf.IsError || !strings.Contains(textOf(bf), "OTAK briefing") {
		t.Fatalf("briefing gagal: %s", textOf(bf))
	}
	if !strings.Contains(textOf(bf), "User suka jawaban super singkat") {
		t.Fatalf("briefing tidak memuat record: %s", textOf(bf))
	}

	// update menghasilkan id baru; lupakan id itu
	newID := parseID(t, textOf(u))
	f := call(t, sess, "brain_forget", map[string]any{"id": newID})
	if f.IsError || !strings.Contains(textOf(f), "OK dihapus") {
		t.Fatalf("forget gagal: %s", textOf(f))
	}
	after := call(t, sess, "brain_status", nil)
	if !strings.Contains(textOf(after), "0 live") {
		t.Fatalf("record belum berkurang: %s", textOf(after))
	}
}

func TestMCPValidationErrorsAreVisibleToModel(t *testing.T) {
	sess := setupSession(t)

	w := call(t, sess, "brain_write", map[string]any{
		"type": "fact", "scope": "shared", "title": "Judul", "body": "",
	})
	if !w.IsError {
		t.Fatalf("write tanpa body seharusnya error: %s", textOf(w))
	}
	if !strings.Contains(textOf(w), "body") {
		t.Fatalf("pesan error harus menjelaskan masalahnya: %s", textOf(w))
	}

	long := call(t, sess, "brain_write", map[string]any{
		"type": "fact", "scope": "shared", "title": "Judul",
		"body": strings.Repeat("x", 500),
	})
	if !long.IsError || !strings.Contains(textOf(long), "400") {
		t.Fatalf("error harus menyebut batas 400: %s", textOf(long))
	}

	missing := call(t, sess, "brain_get", map[string]any{"id": "zzzzzz"})
	if !missing.IsError || !strings.Contains(textOf(missing), "tidak ditemukan") {
		t.Fatalf("get id hilang harus error jelas: %s", textOf(missing))
	}
}

func TestMCPSearchNeedsQueryOrFilter(t *testing.T) {
	sess := setupSession(t)
	res := call(t, sess, "brain_search", map[string]any{})
	if !res.IsError {
		t.Fatalf("search tanpa query seharusnya error")
	}
}
