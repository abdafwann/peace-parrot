package testing

import (
	"database/sql"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/abdafwann/peace-parrot/internal/server"
	pkgdb "github.com/abdafwann/peace-parrot/pkg/database"
	"github.com/golang-migrate/migrate/v4"
	_ "github.com/golang-migrate/migrate/v4/database/sqlite"
	_ "github.com/golang-migrate/migrate/v4/source/file"
	"github.com/labstack/echo/v4"
)

func foreignKeyViolations(t *testing.T, db *pkgdb.DB) []string {
	t.Helper()
	rows, err := db.Query("PRAGMA foreign_key_check")
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var violations []string
	for rows.Next() {
		var table, parent string
		var rowid sql.NullInt64
		var fkid int
		if err := rows.Scan(&table, &rowid, &parent, &fkid); err != nil {
			t.Fatal(err)
		}
		violations = append(violations, table+"->"+parent)
	}
	return violations
}

func TestForeignKeysHoldThroughChannelLifecycle(t *testing.T) {
	e, db, _, cleanup := setupTestServer(t)
	defer cleanup()

	var enabled int
	if err := db.QueryRow("PRAGMA foreign_keys").Scan(&enabled); err != nil || enabled != 1 {
		t.Fatalf("foreign keys are not enforced: %d %v", enabled, err)
	}

	token, admin := registerHelper(t, e, "fkadmin", "Password123!", "Admin", "")
	request := func(method, path, body string, status int) *httptest.ResponseRecorder {
		t.Helper()
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		req.Header.Set(echo.HeaderAuthorization, "Bearer "+token)
		req.Header.Set(echo.HeaderContentType, echo.MIMEApplicationJSON)
		rec := httptest.NewRecorder()
		e.ServeHTTP(rec, req)
		if rec.Code != status {
			t.Fatalf("%s %s: got %d, want %d: %s", method, path, rec.Code, status, rec.Body.String())
		}
		return rec
	}
	var created struct {
		ID        string `json:"id"`
		CreatedBy string `json:"created_by"`
	}
	rec := request(http.MethodPost, "/api/channels", `{"name":"doomed","type":"text"}`, http.StatusCreated)
	if err := json.Unmarshal(rec.Body.Bytes(), &created); err != nil {
		t.Fatal(err)
	}
	if created.CreatedBy != admin.ID {
		t.Fatalf("channel created_by = %q, want the admin %q", created.CreatedBy, admin.ID)
	}

	rec = request(http.MethodPost, "/api/channels/"+created.ID+"/messages", `{"content":"soon gone"}`, http.StatusCreated)
	var msg struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &msg); err != nil {
		t.Fatal(err)
	}
	request(http.MethodPost, "/api/messages/"+msg.ID+"/reactions", `{"emoji":"🔥"}`, http.StatusOK)
	request(http.MethodPost, "/api/channels/"+created.ID+"/pins/"+msg.ID, "", http.StatusOK)
	if _, err := db.Exec(`INSERT INTO channel_read_state (user_id, channel_id, last_message_id) VALUES (?, ?, ?)`, admin.ID, created.ID, msg.ID); err != nil {
		t.Fatal(err)
	}

	request(http.MethodDelete, "/api/channels/"+created.ID, "", http.StatusNoContent)

	for _, q := range []string{
		"SELECT COUNT(*) FROM messages WHERE channel_id = '" + created.ID + "'",
		"SELECT COUNT(*) FROM reactions WHERE message_id = '" + msg.ID + "'",
		"SELECT COUNT(*) FROM pinned_messages WHERE message_id = '" + msg.ID + "'",
		"SELECT COUNT(*) FROM message_requests WHERE message_id = '" + msg.ID + "'",
		"SELECT COUNT(*) FROM channel_read_state WHERE channel_id = '" + created.ID + "'",
	} {
		var n int
		if err := db.QueryRow(q).Scan(&n); err != nil || n != 0 {
			t.Errorf("%s = %d (%v), want 0", q, n, err)
		}
	}
	if v := foreignKeyViolations(t, db); len(v) != 0 {
		t.Fatalf("foreign key violations after channel delete: %v", v)
	}

	// The settings row is created before any account exists; ownership must
	// land on the first admin rather than a placeholder.
	owner, err := server.NewStore(db).ResolveOwnerID()
	if err != nil || owner != admin.ID {
		t.Fatalf("server owner = %q (%v), want %q", owner, err, admin.ID)
	}
}

func TestSystemPlaceholderMigrationKeepsData(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "old.db")
	m, err := migrate.New("file://../migrations", "sqlite://"+filepath.ToSlash(dbPath))
	if err != nil {
		t.Fatal(err)
	}
	if err := m.Migrate(23); err != nil {
		t.Fatal(err)
	}
	old, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatal(err)
	}
	for _, stmt := range []string{
		`INSERT INTO users (id, username, password_hash, display_name, role) VALUES ('u1', 'owner', 'x', 'Owner', 'Admin')`,
		`INSERT INTO server_settings (id, name, owner_id, slow_mode_seconds, description) VALUES ('s1', 'Lounge', 'system', 5, 'desc')`,
		`INSERT INTO channels (id, name, type, topic, position, created_by) VALUES ('c1', 'mine', 'text', 'hi', 7, 'u1')`,
		`INSERT INTO messages (id, channel_id, author_id, content) VALUES ('m1', '1', 'u1', 'kept')`,
	} {
		if _, err := old.Exec(stmt); err != nil {
			t.Fatalf("%s: %v", stmt, err)
		}
	}
	old.Close()

	if err := m.Up(); err != nil {
		t.Fatal(err)
	}
	m.Close()

	db, err := pkgdb.New(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	var seededOwner sql.NullString
	if err := db.QueryRow(`SELECT created_by FROM channels WHERE id = '1'`).Scan(&seededOwner); err != nil || seededOwner.Valid {
		t.Fatalf("seeded channel created_by = %v (%v), want NULL", seededOwner, err)
	}
	var name, topic, createdBy string
	var position int
	if err := db.QueryRow(`SELECT name, topic, position, created_by FROM channels WHERE id = 'c1'`).Scan(&name, &topic, &position, &createdBy); err != nil {
		t.Fatal(err)
	}
	if name != "mine" || topic != "hi" || position != 7 || createdBy != "u1" {
		t.Fatalf("channel changed by migration: %s %s %d %s", name, topic, position, createdBy)
	}
	var settingsName, description string
	var slow int
	var settingsOwner sql.NullString
	if err := db.QueryRow(`SELECT name, description, slow_mode_seconds, owner_id FROM server_settings WHERE id = 's1'`).Scan(&settingsName, &description, &slow, &settingsOwner); err != nil {
		t.Fatal(err)
	}
	if settingsName != "Lounge" || description != "desc" || slow != 5 || settingsOwner.Valid {
		t.Fatalf("settings after migration: %s %s %d %v", settingsName, description, slow, settingsOwner)
	}
	var messages int
	if err := db.QueryRow(`SELECT COUNT(*) FROM messages WHERE channel_id = '1'`).Scan(&messages); err != nil || messages != 1 {
		t.Fatalf("messages in rebuilt channel = %d (%v)", messages, err)
	}
	if v := foreignKeyViolations(t, db); len(v) != 0 {
		t.Fatalf("foreign key violations after migration: %v", v)
	}
	if owner, err := server.NewStore(db).ResolveOwnerID(); err != nil || owner != "u1" {
		t.Fatalf("owner after migration = %q (%v), want u1", owner, err)
	}
}
