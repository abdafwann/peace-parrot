package websocket

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	gorilla "github.com/gorilla/websocket"
)

// connectPair dials a test server and returns the browser-side connection and
// the hub client wrapping the server-side connection.
func connectPair(t *testing.T, hub *Hub, id, owner string, startWriter bool) (*gorilla.Conn, *Client) {
	t.Helper()
	upgraded := make(chan *gorilla.Conn, 1)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := (&gorilla.Upgrader{}).Upgrade(w, r, nil)
		if err == nil {
			upgraded <- conn
		}
	}))
	t.Cleanup(server.Close)
	browser, _, err := gorilla.DefaultDialer.Dial("ws"+strings.TrimPrefix(server.URL, "http"), nil)
	if err != nil {
		t.Fatal(err)
	}
	client := NewClient(id, owner, owner, <-upgraded)
	t.Cleanup(func() { _ = browser.Close(); client.Close(gorilla.CloseNormalClosure, "") })
	if startWriter {
		go client.WritePump()
	}
	hub.Register(client)
	hub.Activate(client)
	return browser, client
}

func readEvent(t *testing.T, conn *gorilla.Conn, want string) {
	t.Helper()
	_ = conn.SetReadDeadline(time.Now().Add(2 * time.Second))
	for {
		var message Message
		if err := conn.ReadJSON(&message); err != nil {
			t.Fatalf("waiting for %s: %v", want, err)
		}
		if message.Type == want {
			return
		}
	}
}

func TestPrivateBlockEventReachesOnlyOwnerSessions(t *testing.T) {
	hub := NewHub()
	go hub.Run()
	first, _ := connectPair(t, hub, "a1", "a", true)
	second, _ := connectPair(t, hub, "a2", "a", true)
	other, _ := connectPair(t, hub, "b1", "b", true)
	for _, conn := range []*gorilla.Conn{first, second, other} {
		readEvent(t, conn, "presence_sync")
	}
	hub.SendToUser("a", "user_blocks_updated", nil)
	readEvent(t, first, "user_blocks_updated")
	readEvent(t, second, "user_blocks_updated")
	_ = other.SetReadDeadline(time.Now().Add(150 * time.Millisecond))
	for {
		var message Message
		if err := other.ReadJSON(&message); err != nil {
			break
		}
		if message.Type == "user_blocks_updated" {
			t.Fatal("other user received private block event")
		}
	}
}

// A connection that never drains its queue must not stall delivery to others.
func TestStalledClientDoesNotBlockOtherClients(t *testing.T) {
	hub := NewHub()
	go hub.Run()
	// The stalled client has no writer, so its queue fills and is never drained.
	_, stalled := connectPair(t, hub, "stalled", "s", false)
	healthy, _ := connectPair(t, hub, "healthy", "h", true)
	readEvent(t, healthy, "presence_sync")

	payload := strings.Repeat("x", 1024)
	done := make(chan struct{})
	go func() {
		for i := 0; i < sendBufferSize*4; i++ {
			hub.BroadcastAll("tick", map[string]string{"n": fmt.Sprint(i), "pad": payload})
		}
		hub.BroadcastAll("last", nil)
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("broadcasting blocked behind a stalled client")
	}
	readEvent(t, healthy, "last")
	select {
	case <-stalled.done:
	case <-time.After(2 * time.Second):
		t.Fatal("stalled client was not disconnected")
	}
}

func TestUnregisterWithFullQueueDoesNotDeadlock(t *testing.T) {
	hub := NewHub()
	go hub.Run()
	_, client := connectPair(t, hub, "c1", "u1", true)
	// Fill the hub queue, then unregister: the offline presence event is
	// produced on the hub goroutine itself.
	go func() {
		for i := 0; i < 2000; i++ {
			hub.BroadcastAll("tick", nil)
		}
	}()
	hub.Unregister(client)
	finished := make(chan struct{})
	go func() {
		hub.BroadcastAll("after", nil)
		close(finished)
	}()
	select {
	case <-finished:
	case <-time.After(5 * time.Second):
		t.Fatal("hub deadlocked")
	}
}
