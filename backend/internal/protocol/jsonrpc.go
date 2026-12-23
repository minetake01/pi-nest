package protocol

import (
	"encoding/json"
	"fmt"
)

const (
	MethodNotFound = -32601
	InvalidParams  = -32602
	InternalError  = -32603
	ServerError    = -32000
)

// RPCError is both the wire error object and a Go error.
type RPCError struct {
	Code    int             `json:"code"`
	Message string          `json:"message"`
	Data    json.RawMessage `json:"data,omitempty"`
}

func (e *RPCError) Error() string {
	return e.Message
}

type Message struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method,omitempty"`
	Params  json.RawMessage `json:"params,omitempty"`
	Result  json.RawMessage `json:"result,omitempty"`
	Error   *RPCError       `json:"error,omitempty"`
}

func NewMethodNotFound(method string) *RPCError {
	return &RPCError{
		Code:    MethodNotFound,
		Message: fmt.Sprintf("Method not found: %s", method),
	}
}

func Parse(data []byte) (*Message, error) {
	var message Message
	if err := json.Unmarshal(data, &message); err != nil {
		return nil, fmt.Errorf("parse JSON-RPC message: %w", err)
	}
	if message.JSONRPC != "2.0" {
		return nil, fmt.Errorf("JSON-RPC message must use version 2.0")
	}
	if message.Method != "" && (message.Result != nil || message.Error != nil) {
		return nil, fmt.Errorf("JSON-RPC message cannot contain both method and result/error")
	}
	return &message, nil
}

func (m *Message) IsRequest() bool {
	return m.Method != "" && m.ID != nil
}

func (m *Message) IsNotification() bool {
	return m.Method != "" && m.ID == nil
}

func (m *Message) IsResponse() bool {
	return m.Method == "" && m.ID != nil
}

func IDKey(id json.RawMessage) string {
	return string(id)
}

func MarshalRequest(id int64, method string, params any) ([]byte, error) {
	idJSON, err := json.Marshal(id)
	if err != nil {
		return nil, fmt.Errorf("encode JSON-RPC id: %w", err)
	}
	paramsJSON, err := marshalOptional(params)
	if err != nil {
		return nil, fmt.Errorf("encode JSON-RPC params: %w", err)
	}
	return marshal(messageWire{
		JSONRPC: "2.0",
		ID:      idJSON,
		Method:  method,
		Params:  paramsJSON,
	})
}

func MarshalNotification(method string, params any) ([]byte, error) {
	paramsJSON, err := marshalOptional(params)
	if err != nil {
		return nil, fmt.Errorf("encode JSON-RPC params: %w", err)
	}
	return marshal(messageWire{
		JSONRPC: "2.0",
		Method:  method,
		Params:  paramsJSON,
	})
}

func MarshalResult(id json.RawMessage, result any) ([]byte, error) {
	resultJSON, err := marshalValue(result)
	if err != nil {
		return nil, fmt.Errorf("encode JSON-RPC result: %w", err)
	}
	return marshal(messageWire{
		JSONRPC: "2.0",
		ID:      id,
		Result:  resultJSON,
	})
}

func MarshalError(id json.RawMessage, rpcErr *RPCError) ([]byte, error) {
	if rpcErr == nil {
		rpcErr = &RPCError{Code: InternalError, Message: "internal error"}
	}
	return marshal(messageWire{
		JSONRPC: "2.0",
		ID:      id,
		Error:   rpcErr,
	})
}

type messageWire struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method,omitempty"`
	Params  json.RawMessage `json:"params,omitempty"`
	Result  json.RawMessage `json:"result,omitempty"`
	Error   *RPCError       `json:"error,omitempty"`
}

func marshal(value messageWire) ([]byte, error) {
	data, err := json.Marshal(value)
	if err != nil {
		return nil, fmt.Errorf("encode JSON-RPC message: %w", err)
	}
	return data, nil
}

func marshalOptional(value any) (json.RawMessage, error) {
	if value == nil {
		return nil, nil
	}
	return marshalValue(value)
}

func marshalValue(value any) (json.RawMessage, error) {
	if value == nil {
		return json.RawMessage("null"), nil
	}
	data, err := json.Marshal(value)
	if err != nil {
		return nil, err
	}
	return data, nil
}
