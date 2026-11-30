package agentbridge

import (
	"context"
	"encoding/json"
	"errors"
	"log"
	"net"
	"strings"
	"sync"
	"testing"
	"time"
)

type heartbeatWriteObserver struct {
	net.Conn
	started chan struct{}
	once    sync.Once
}

func (conn *heartbeatWriteObserver) Write(data []byte) (int, error) {
	conn.once.Do(func() { close(conn.started) })
	return conn.Conn.Write(data)
}

func TestConcurrentTurnWriteCannotExtendHeartbeatDeadline(t *testing.T) {
	client, server := net.Pipe()
	defer server.Close()
	defer client.Close()
	observed := &heartbeatWriteObserver{Conn: client, started: make(chan struct{})}
	socket := NewWebSocketConnection(observed, nil, 4096)
	heartbeatCtx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	heartbeatDone := make(chan error, 1)
	turnDone := make(chan error, 1)
	go func() {
		heartbeatDone <- socket.SendJSON(heartbeatCtx, map[string]string{"type": "heartbeat"})
	}()
	<-observed.started
	go func() {
		turnDone <- socket.SendJSON(context.Background(), map[string]string{"domain": "agent_turn"})
	}()
	// The peer never reads. A concurrent turn must not clear the heartbeat's deadline.
	select {
	case err := <-heartbeatDone:
		if err == nil {
			t.Fatal("blocked heartbeat unexpectedly succeeded")
		}
	case <-time.After(time.Second):
		t.Fatal("concurrent writer extended the heartbeat write deadline")
	}
	_ = client.Close()
	select {
	case <-turnDone:
	case <-time.After(time.Second):
		t.Fatal("turn writer did not stop after connection closed")
	}
}

func TestCloseInterruptsBlockedWebSocketWrite(t *testing.T) {
	for _, peerClosing := range []bool{false, true} {
		name := "heartbeat"
		if peerClosing {
			name = "peer_close_reply"
		}
		t.Run(name, func(t *testing.T) {
			client, server := net.Pipe()
			defer server.Close()
			defer client.Close()
			observed := &heartbeatWriteObserver{Conn: client, started: make(chan struct{})}
			socket := NewWebSocketConnection(observed, nil, 4096)
			writeDone := make(chan error, 1)
			go func() {
				if peerClosing {
					_, err := socket.ReceiveEvent(context.Background())
					writeDone <- err
					return
				}
				writeDone <- socket.SendJSON(context.Background(), map[string]string{"type": "heartbeat"})
			}()
			if peerClosing {
				_ = server.SetWriteDeadline(time.Now().Add(time.Second))
				writeServerFrame(server, true, 0x8, []byte{0x03, 0xe8})
			}
			select {
			case <-observed.started:
			case <-time.After(time.Second):
				t.Fatal("writer did not start")
			}
			// The peer never reads. Close must interrupt the write even when
			// a close reply already holds both closeMu and writeMu.
			closed := make(chan struct{}, 2)
			for i := 0; i < 2; i++ {
				go func() {
					_ = socket.Close()
					closed <- struct{}{}
				}()
			}
			deadline := time.NewTimer(1500 * time.Millisecond)
			defer deadline.Stop()
			for i := 0; i < 2; i++ {
				select {
				case <-closed:
				case <-deadline.C:
					t.Fatal("Close did not interrupt the blocked write within its one-second timeout")
				}
			}
			select {
			case err := <-writeDone:
				if err == nil {
					t.Fatal("blocked write unexpectedly succeeded")
				}
			case <-time.After(time.Second):
				t.Fatal("writer did not stop after Close")
			}
		})
	}
}

func startHeartbeatConsumer(t *testing.T, notify func(Event)) net.Conn {
	t.Helper()
	client, server := net.Pipe()
	ctx, cancel := context.WithCancel(context.Background())
	service := &Service{
		ctx: ctx, notify: notify, media: NewMediaStore(t.TempDir()),
		config: Config{HeartbeatInterval: 10 * time.Millisecond, HeartbeatTimeout: time.Second},
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		_ = service.consumeConnection(NewWebSocketConnection(client, nil, 4096))
	}()
	t.Cleanup(func() {
		cancel()
		_ = client.Close()
		_ = server.Close()
		select {
		case <-done:
		case <-time.After(3 * time.Second):
			t.Error("heartbeat consumer did not stop")
		}
	})
	_ = server.SetDeadline(time.Now().Add(3 * time.Second))
	return server
}

func expectHeartbeat(t *testing.T, server net.Conn) {
	t.Helper()
	var payload map[string]any
	raw := readClientFramePayload(server)
	if err := json.Unmarshal(raw, &payload); err != nil || payload["type"] != "heartbeat" {
		t.Fatalf("expected heartbeat, got %q (err=%v)", raw, err)
	}
}

type heartbeatLogWriter chan string

func (writer heartbeatLogWriter) Write(data []byte) (int, error) {
	writer <- string(data)
	return len(data), nil
}

func TestHeartbeatLogsSuccessfulSendTime(t *testing.T) {
	entries := make(heartbeatLogWriter, 32)
	previous := log.Writer()
	log.SetOutput(entries)
	t.Cleanup(func() { log.SetOutput(previous) })
	server := startHeartbeatConsumer(t, nil)
	started := time.Now()
	for i := 0; i < 3; i++ {
		expectHeartbeat(t, server)
		select {
		case entry := <-entries:
			_, timestamp, ok := strings.Cut(entry, "bridge heartbeat sent sent_at=")
			if !ok {
				t.Fatalf("unexpected heartbeat log: %q", entry)
			}
			sentAt, err := time.Parse(time.RFC3339Nano, strings.TrimSpace(timestamp))
			if err != nil || sentAt.Before(started) || sentAt.After(time.Now()) {
				t.Fatalf("invalid heartbeat send timestamp: %q (%v)", timestamp, err)
			}
		case <-time.After(time.Second):
			t.Fatal("successful heartbeat was not logged")
		}
	}
}

func TestHeartbeatAckKeepsConnectionAliveUntilReceiveTimeout(t *testing.T) {
	client, server := net.Pipe()
	defer client.Close()
	defer server.Close()
	service := &Service{
		ctx: context.Background(),
		config: Config{
			HeartbeatInterval: 10 * time.Millisecond,
			HeartbeatTimeout:  100 * time.Millisecond,
		},
	}
	done := make(chan error, 1)
	go func() { done <- service.consumeConnection(NewWebSocketConnection(client, nil, 4096)) }()
	_ = server.SetDeadline(time.Now().Add(3 * time.Second))
	// Acks alone keep the connection alive beyond its 110 ms receive timeout.
	for until := time.Now().Add(250 * time.Millisecond); time.Now().Before(until); {
		expectHeartbeat(t, server)
		writeServerFrame(server, true, 0x1, []byte(`{"type":"heartbeat_ack"}`))
	}
	select {
	case err := <-done:
		t.Fatalf("connection ended despite heartbeat acks: %v", err)
	default:
	}
	// Continue accepting writes, but stop acknowledging to exercise receive expiry.
	drained := make(chan struct{})
	go func() {
		defer close(drained)
		for {
			var frame [4096]byte
			if _, err := server.Read(frame[:]); err != nil {
				return
			}
		}
	}()
	defer func() { _ = server.Close(); <-drained }()
	select {
	case err := <-done:
		// The socket deadline can fire before the context deadline, returning
		// a wrapped net.Error instead of context.DeadlineExceeded.
		var timeout net.Error
		if !errors.As(err, &timeout) || !timeout.Timeout() {
			t.Fatalf("expected receive timeout, got %v", err)
		}
	case <-time.After(time.Second):
		t.Fatal("connection did not expire after heartbeat acks stopped")
	}
}

func TestHeartbeatContinuesWhileMessageHandlerIsBusy(t *testing.T) {
	entered := make(chan struct{})
	release := make(chan struct{})
	server := startHeartbeatConsumer(t, func(Event) {
		close(entered)
		<-release
	})
	t.Cleanup(func() { close(release) })
	writeExtendedServerFrame(server, []byte(`{"id":"message-1","source":"agenrena","conversation_id":"conversation-1","message_type":"text","text":"hello","sender":{"id":"user-1"}}`))
	select {
	case <-entered:
	case <-time.After(3 * time.Second):
		t.Fatal("message handler did not start")
	}
	for i := 0; i < 3; i++ {
		expectHeartbeat(t, server)
	}
}

func TestHeartbeatAckIsConsumedBeforeMessageRouting(t *testing.T) {
	events := make(chan Event, 2)
	server := startHeartbeatConsumer(t, func(event Event) { events <- event })
	// Even additional message-like fields must not turn a control ack into a task.
	writeExtendedServerFrame(server, []byte(`{"type":"heartbeat_ack","id":"ack","source":"agenrena","conversation_id":"conversation-1","message_type":"text","text":"control","sender":{"id":"user-1"}}`))
	writeExtendedServerFrame(server, []byte(`{"id":"message-1","source":"agenrena","conversation_id":"conversation-1","message_type":"text","text":"hello","sender":{"id":"user-1"}}`))
	select {
	case event := <-events:
		message, ok := event.Params.(*IncomingMessage)
		if event.Method != "messages/received" || !ok || message.ID != "message-1" {
			t.Fatalf("unexpected forwarded event: %+v", event)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("normal message was not delivered after heartbeat ack")
	}
	expectHeartbeat(t, server)
}

func TestHeartbeatResumesAfterPresenceCloseReconnect(t *testing.T) {
	firstClient, firstServer := net.Pipe()
	secondClient, secondServer := net.Pipe()
	ctx, cancel := context.WithCancel(context.Background())
	dialed := make(chan struct{}, 1)
	service := NewService(Config{
		HeartbeatInterval: 10 * time.Millisecond,
		HeartbeatTimeout:  time.Second, MaxBackoff: time.Millisecond,
		WebSocketDialer: func(context.Context, string, int, string) (*WebSocketConnection, error) {
			dialed <- struct{}{}
			return NewWebSocketConnection(secondClient, nil, 4096), nil
		},
	})
	service.ctx, service.cancel = ctx, cancel
	service.socket = NewWebSocketConnection(firstClient, nil, 4096)
	t.Cleanup(func() {
		cancel()
		_ = firstServer.Close()
		_ = secondServer.Close()
		_ = service.Close()
	})
	service.wg.Add(1)
	go service.connectionLoop("ws://test/", service.socket)
	_ = firstServer.SetDeadline(time.Now().Add(3 * time.Second))
	// 4009: the backend's presence lease expired or another connection replaced it.
	writeServerFrame(firstServer, true, 0x8, []byte{0x0f, 0xa9})
	readClientFrame(firstServer)
	select {
	case <-dialed:
	case <-time.After(3 * time.Second):
		t.Fatal("bridge did not reconnect after close 4009")
	}
	_ = secondServer.SetDeadline(time.Now().Add(3 * time.Second))
	expectHeartbeat(t, secondServer)
	writeServerFrame(secondServer, true, 0x1, []byte(`{"type":"heartbeat_ack"}`))
	expectHeartbeat(t, secondServer)
}
