package endpoint

import (
	"context"
	"encoding/json"
	"fmt"
)

// EntryWebSocket is a function that talks over a WebSocket. MethodWebSocket is
// what its routes have for a method, so that they never answer plain requests.
const (
	EntryWebSocket  = "websocket"
	MethodWebSocket = "WEBSOCKET"
)

// Message goes over a WebSocket, in either direction.
type Message struct {
	Text *string `json:"text,omitempty"`
	Data []byte  `json:"data,omitempty"` // of a binary message, when Text is nil
}

// TextMessage returns a text message.
func TextMessage(s string) Message { return Message{Text: &s} }

// Bytes is the content, whatever the kind.
func (m Message) Bytes() []byte {
	if m.Text != nil {
		return []byte(*m.Text)
	}
	return m.Data
}

// Close is how a connection ends. As an error of Socket.Receive it says that the
// client left.
type Close struct {
	Code   int    `json:"code"`
	Reason string `json:"reason,omitempty"`
}

func (c *Close) Error() string { return fmt.Sprintf("closed with %d %s", c.Code, c.Reason) }

// Types of the calls of a function that is not stateful.
const (
	SocketConnect    = "connect"
	SocketMessage    = "message"
	SocketDisconnect = "disconnect"
)

// SocketInput is the payload of a call with a WebSocket function. A stateful one
// gets a single call, of the type connect.
type SocketInput struct {
	Type       string `json:"type"`
	Connection string `json:"connection"`
	Message
	// Query and Headers are those of the client's request, at connect only.
	Query   map[string]string `json:"query,omitempty"`
	Headers map[string]string `json:"headers,omitempty"`
	// Session is what the last call of the connection left. Not for stateful ones.
	Session json.RawMessage `json:"session,omitempty"`
}

// Socket is a connection that one call serves from its beginning to its end.
type Socket interface {
	// Accept comes first and once: until then the function can still refuse.
	Accept(ctx context.Context) error
	Send(m Message) error
	// Receive waits for a message of the client. After an error there is no more.
	Receive(ctx context.Context) (Message, error)
}
