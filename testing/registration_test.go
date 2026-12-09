package testing

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/labstack/echo/v4"
)

func registerRaw(e *echo.Echo, username, invite string) *httptest.ResponseRecorder {
	body, _ := json.Marshal(map[string]string{"username": username, "password": "Password123!", "invite_code": invite})
	req := httptest.NewRequest(http.MethodPost, "/api/auth/register", strings.NewReader(string(body)))
	req.Header.Set(echo.HeaderContentType, echo.MIMEApplicationJSON)
	rec := httptest.NewRecorder()
	e.ServeHTTP(rec, req)
	return rec
}

func validateCode(e *echo.Echo, code string) int {
	rec := httptest.NewRecorder()
	e.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/invites/validate/"+code, nil))
	return rec.Code
}

func TestFirstAdminRequiresSetupToken(t *testing.T) {
	e, _, _, cleanup := setupTestServer(t)
	defer cleanup()

	for _, code := range []string{"", "WRONG-TOKEN-123456"} {
		if rec := registerRaw(e, "intruder", code); rec.Code != http.StatusForbidden {
			t.Fatalf("first registration with %q = %d: %s", code, rec.Code, rec.Body.String())
		}
	}
	if got := validateCode(e, strings.ToLower(testSetupToken)); got != http.StatusOK {
		t.Fatalf("setup token not shown as valid before setup: %d", got)
	}

	// Many simultaneous first registrations: exactly one becomes admin.
	var wg sync.WaitGroup
	codes := make([]int, 10)
	for i := range codes {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			codes[i] = registerRaw(e, fmt.Sprintf("racer%d", i), testSetupToken).Code
		}(i)
	}
	wg.Wait()
	created := 0
	for _, c := range codes {
		if c == http.StatusCreated {
			created++
		}
	}
	if created != 1 {
		t.Fatalf("%d accounts created with the setup token, want 1 (codes %v)", created, codes)
	}
	if got := validateCode(e, testSetupToken); got == http.StatusOK {
		t.Fatal("setup token still valid after setup")
	}
	if rec := registerRaw(e, "latecomer", testSetupToken); rec.Code == http.StatusCreated {
		t.Fatal("setup token registered a second account")
	}
}

func TestInviteCanOnlyBeUsedOnceUnderConcurrency(t *testing.T) {
	e, _, _, cleanup := setupTestServer(t)
	defer cleanup()
	admin, _ := registerHelper(t, e, "inviteadmin", "Password123!", "Admin", "")
	code := createInviteHelper(t, e, admin, 1)

	var wg sync.WaitGroup
	codes := make([]int, 10)
	for i := range codes {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			codes[i] = registerRaw(e, fmt.Sprintf("guest%d", i), code).Code
		}(i)
	}
	wg.Wait()
	created := 0
	for _, c := range codes {
		if c == http.StatusCreated {
			created++
		} else if c != http.StatusBadRequest {
			t.Errorf("unexpected status %d", c)
		}
	}
	if created != 1 {
		t.Fatalf("%d accounts created from one invite, want 1 (codes %v)", created, codes)
	}
}

func TestDuplicateUsernameDoesNotConsumeInvite(t *testing.T) {
	e, _, _, cleanup := setupTestServer(t)
	defer cleanup()
	admin, _ := registerHelper(t, e, "dupadmin", "Password123!", "Admin", "")
	code := createInviteHelper(t, e, admin, 1)
	if rec := registerRaw(e, "dupadmin", code); rec.Code != http.StatusConflict {
		t.Fatalf("duplicate username = %d: %s", rec.Code, rec.Body.String())
	}
	if rec := registerRaw(e, "freshname", code); rec.Code != http.StatusCreated {
		t.Fatalf("invite was consumed by the failed registration: %d %s", rec.Code, rec.Body.String())
	}
}
