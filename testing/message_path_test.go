package testing

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/abdafwann/peace-parrot/internal/auth"
	"github.com/abdafwann/peace-parrot/internal/channel"
	"github.com/abdafwann/peace-parrot/internal/database"
	"github.com/abdafwann/peace-parrot/internal/message"
	"github.com/abdafwann/peace-parrot/internal/moderation"
	"github.com/abdafwann/peace-parrot/internal/user"
	pkgdb "github.com/abdafwann/peace-parrot/pkg/database"
	"github.com/labstack/echo/v4"
)

type messageEvent struct {
	kind      string
	channelID string
	messageID string
	content   string
}

type messageFixture struct {
	t      *testing.T
	e      *echo.Echo
	db     *pkgdb.DB
	jwt    *auth.SessionManager
	users  *user.Store
	mu     sync.Mutex
	events []messageEvent
}

func newMessageFixture(t *testing.T) *messageFixture {
	t.Helper()
	dbPath := filepath.Join(t.TempDir(), "messages.db")
	if err := database.RunMigrations(dbPath, "../migrations"); err != nil {
		t.Fatal(err)
	}
	db, err := pkgdb.New(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	f := &messageFixture{t: t, db: db, jwt: auth.NewSessionManager(db, time.Hour), users: user.NewStore(db)}
	store := message.NewStore(db)
	h := message.NewHandler(store, f.users)
	h.SetChannelChecker(channel.NewStore(db))
	h.SetMessageNotifier(func(m *message.Message, _ string) { f.record(messageEvent{"message", m.ChannelID, m.ID, m.Content}) })
	h.SetEditNotifier(func(m *message.Message) { f.record(messageEvent{"message_edit", m.ChannelID, m.ID, m.Content}) })
	h.SetDeleteNotifier(func(c, id string) { f.record(messageEvent{"message_delete", c, id, ""}) })
	pins := message.NewPinHandler(store)
	requireAuth := auth.AuthMiddleware(f.jwt, moderation.NewStore(db))
	f.e = echo.New()
	api := f.e.Group("/api", requireAuth)
	api.GET("/channels/:id/messages", h.List)
	api.POST("/channels/:id/messages", h.Create)
	api.GET("/channels/:id/pins", pins.ListPins)
	api.POST("/channels/:id/pins/:messageId", pins.Pin)
	api.PATCH("/messages/:id", h.Update)
	api.DELETE("/messages/:id", h.Delete)
	api.GET("/messages/search", h.Search)
	return f
}

func (f *messageFixture) record(ev messageEvent) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.events = append(f.events, ev)
}

func (f *messageFixture) user(name, role string) string {
	f.t.Helper()
	u := &user.User{Username: name, PasswordHash: "unused", Role: role}
	if err := f.users.CreateUser(u); err != nil {
		f.t.Fatal(err)
	}
	token, err := f.jwt.GenerateToken(u.ID, u.Username)
	if err != nil {
		f.t.Fatal(err)
	}
	return token
}

func (f *messageFixture) do(method, path, token, body string, status int) *httptest.ResponseRecorder {
	f.t.Helper()
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	req.Header.Set(echo.HeaderAuthorization, "Bearer "+token)
	req.Header.Set(echo.HeaderContentType, echo.MIMEApplicationJSON)
	rec := httptest.NewRecorder()
	f.e.ServeHTTP(rec, req)
	if rec.Code != status {
		f.t.Fatalf("%s %s: got %d, want %d: %s", method, path, rec.Code, status, rec.Body.String())
	}
	return rec
}

func (f *messageFixture) send(token, channelID, content string) string {
	f.t.Helper()
	rec := f.do(http.MethodPost, "/api/channels/"+channelID+"/messages", token, fmt.Sprintf(`{"content":%q}`, content), http.StatusCreated)
	var m struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &m); err != nil || m.ID == "" {
		f.t.Fatalf("bad create response %s", rec.Body.String())
	}
	return m.ID
}

type listedMessage struct {
	ID          string               `json:"id"`
	Content     string               `json:"content"`
	Attachments []message.Attachment `json:"attachments"`
	DeletedAt   *string              `json:"deleted_at"`
}

func (f *messageFixture) list(token, query string) []listedMessage {
	f.t.Helper()
	rec := f.do(http.MethodGet, "/api/channels/1/messages"+query, token, "", http.StatusOK)
	var out []listedMessage
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		f.t.Fatal(err)
	}
	return out
}

func TestMessageHistoryPaginatesInOrderWithoutDuplicates(t *testing.T) {
	f := newMessageFixture(t)
	token := f.user("pager", "Member")
	var sent []string
	for i := 0; i < 25; i++ {
		sent = append(sent, f.send(token, "1", fmt.Sprintf("m%02d", i)))
		time.Sleep(time.Millisecond)
	}
	var got []string
	before := ""
	for {
		query := "?limit=10"
		if before != "" {
			query += "&before=" + before
		}
		page := f.list(token, query)
		if len(page) == 0 {
			break
		}
		for _, m := range page {
			got = append(got, m.ID)
		}
		before = page[len(page)-1].ID
	}
	if len(got) != len(sent) {
		t.Fatalf("paged %d messages, want %d", len(got), len(sent))
	}
	for i := range got {
		if got[i] != sent[len(sent)-1-i] {
			t.Fatalf("position %d: got %s, want %s", i, got[i], sent[len(sent)-1-i])
		}
	}
}

func TestDeletedMessagesDoNotExposeContent(t *testing.T) {
	f := newMessageFixture(t)
	token := f.user("deleter", "Member")
	id := f.send(token, "1", "secret plans")
	f.do(http.MethodPost, "/api/channels/1/pins/"+id, token, "", http.StatusOK)
	f.do(http.MethodDelete, "/api/messages/"+id, token, "", http.StatusNoContent)

	history := f.list(token, "")
	if len(history) != 1 || history[0].DeletedAt == nil || history[0].Content != "" || len(history[0].Attachments) != 0 {
		t.Fatalf("deleted message leaked: %+v", history)
	}
	pins := f.do(http.MethodGet, "/api/channels/1/pins", token, "", http.StatusOK)
	if strings.Contains(pins.Body.String(), "secret") {
		t.Fatalf("pinned deleted message leaked: %s", pins.Body.String())
	}
	search := f.do(http.MethodGet, "/api/messages/search?q=secret", token, "", http.StatusOK)
	if strings.Contains(search.Body.String(), "secret") {
		t.Fatalf("search returned deleted message: %s", search.Body.String())
	}
}

func TestMessageEditsAndDeletesAreBroadcastAndAuthorized(t *testing.T) {
	f := newMessageFixture(t)
	author := f.user("author", "Member")
	other := f.user("other", "Member")
	admin := f.user("boss", "Admin")
	id := f.send(author, "1", "hello")

	f.do(http.MethodPatch, "/api/messages/"+id, other, `{"content":"hijacked"}`, http.StatusForbidden)
	f.do(http.MethodPatch, "/api/messages/"+id, admin, `{"content":"hijacked"}`, http.StatusForbidden)
	f.do(http.MethodPatch, "/api/messages/"+id, author, `{"content":"edited 👋"}`, http.StatusOK)
	f.do(http.MethodDelete, "/api/messages/"+id, other, "", http.StatusForbidden)
	f.do(http.MethodDelete, "/api/messages/"+id, admin, "", http.StatusNoContent)
	f.do(http.MethodDelete, "/api/messages/"+id, admin, "", http.StatusNoContent)

	want := []messageEvent{
		{"message", "1", id, "hello"},
		{"message_edit", "1", id, "edited 👋"},
		{"message_delete", "1", id, ""},
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if fmt.Sprint(f.events) != fmt.Sprint(want) {
		t.Fatalf("events = %v, want %v", f.events, want)
	}
}

func TestMessagesRequireExistingTextChannel(t *testing.T) {
	f := newMessageFixture(t)
	token := f.user("sender", "Member")
	f.do(http.MethodPost, "/api/channels/missing/messages", token, `{"content":"hi"}`, http.StatusNotFound)
	f.do(http.MethodPost, "/api/channels/4/messages", token, `{"content":"hi"}`, http.StatusBadRequest)
	long := strings.Repeat("é", 4000)
	f.do(http.MethodPost, "/api/channels/1/messages", token, fmt.Sprintf(`{"content":%q}`, long), http.StatusCreated)
	f.do(http.MethodPost, "/api/channels/1/messages", token, fmt.Sprintf(`{"content":%q}`, long+"é"), http.StatusBadRequest)
}

func TestSearchTreatsWildcardsLiterally(t *testing.T) {
	f := newMessageFixture(t)
	token := f.user("searcher", "Member")
	f.send(token, "1", "plain words")
	f.send(token, "1", "100% sure")
	rec := f.do(http.MethodGet, "/api/messages/search?q=%25", token, "", http.StatusOK)
	var out []listedMessage
	_ = json.Unmarshal(rec.Body.Bytes(), &out)
	if len(out) != 1 || out[0].Content != "100% sure" {
		t.Fatalf("wildcard search = %s", rec.Body.String())
	}
}
