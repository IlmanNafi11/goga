// Package openaiapi holds the published language: OpenAI-compatible wire
// types and the single error envelope. Source of truth:
// docs/architecture/contracts.md. It must never import internal packages
// or fiber (arch-check R4).
package openaiapi

import (
	crand "crypto/rand"
	"encoding/binary"
	"encoding/json"
	"time"
)

// Code is the machine-readable error code (closed list, contracts.md).
// New codes are a breaking change for exhaustive callers.
type Code string

const (
	CodeInvalidAPIKey          Code = "invalid_api_key"
	CodeAPIKeyExpired          Code = "api_key_expired"
	CodeInvalidRequest         Code = "invalid_request"
	CodeUnsupportedEndpoint    Code = "unsupported_endpoint"
	CodeRateLimited            Code = "rate_limited"
	CodeModelNotAllowed        Code = "model_not_allowed"
	CodeIPNotAllowed           Code = "ip_not_allowed"
	CodeProviderUnavailable    Code = "provider_unavailable"
	CodeNoProviderConfigured   Code = "no_provider_configured"
	CodeAPIKeyStoreUnavailable Code = "apikey_store_unavailable"
	CodeUnauthorizedAdmin      Code = "unauthorized_admin"
	CodeForbiddenAdmin         Code = "forbidden_admin"
	CodeOAuthStateInvalid      Code = "oauth_state_invalid"
	CodeOAuthDenied            Code = "oauth_denied"
	CodeUserNotFound           Code = "user_not_found"
	CodeProviderNotFound       Code = "provider_not_found"
	CodeNotFound               Code = "not_found"
	CodeConflict               Code = "conflict"
	CodeValidationFailed       Code = "validation_failed"
	CodeInternalError          Code = "internal_error"
)

// Status returns the HTTP status documented for code in contracts.md.
func Status(code Code) int {
	switch code {
	case CodeInvalidAPIKey, CodeAPIKeyExpired, CodeUnauthorizedAdmin, CodeOAuthStateInvalid, CodeOAuthDenied:
		return 401
	case CodeForbiddenAdmin, CodeModelNotAllowed, CodeIPNotAllowed:
		return 403
	case CodeInvalidRequest:
		return 400
	case CodeUnsupportedEndpoint, CodeUserNotFound, CodeProviderNotFound, CodeNotFound:
		return 404
	case CodeRateLimited:
		return 429
	case CodeProviderUnavailable:
		return 502
	case CodeNoProviderConfigured, CodeAPIKeyStoreUnavailable:
		return 503
	case CodeConflict:
		return 409
	case CodeValidationFailed:
		return 422
	case CodeInternalError:
		return 500
	default:
		return 500
	}
}

// errorType maps an HTTP class to the OpenAI-style error type.
// type is for humans and SDK compatibility; code is the contract.
func errorType(code Code) string {
	switch Status(code) {
	case 429:
		return "rate_limit_error"
	case 500, 502, 503:
		return "server_error"
	default:
		return "invalid_request_error"
	}
}

// Err is the error body inside the envelope. Field order matches the
// contract example; param is always present (null when unset).
type Err struct {
	Message   string  `json:"message"`
	Type      string  `json:"type"`
	Code      Code    `json:"code"`
	Param     *string `json:"param"`
	RequestID string  `json:"request_id"`
}

// Envelope is the single error shape for every HTTP error in the system.
type Envelope struct {
	Err Err `json:"error"`
}

// internalErrorFallback is the byte-identical envelope returned when an
// envelope cannot be marshalled (R12-2: single source for both callers).
const internalErrorFallback = `{"error":{"message":"internal","type":"server_error","code":"internal_error","param":null,"request_id":""}}`

// MarshalEnvelope serializes env, falling back to the internal_error
// envelope (empty request id) if marshalling ever fails.
func MarshalEnvelope(env *Envelope) []byte {
	b, err := json.Marshal(env)
	if err != nil {
		return []byte(internalErrorFallback)
	}
	return b
}

// NewError builds the envelope for one machine code.
// message must never contain a stack trace, SQL error text or connection material.
func NewError(requestID string, code Code, message string) *Envelope {
	return &Envelope{Err: Err{
		Message:   message,
		Type:      errorType(code),
		Code:      code,
		Param:     nil,
		RequestID: requestID,
	}}
}

// Error makes *Envelope usable as an error value.
func (e *Envelope) Error() string { return e.Err.Message }

// RequestIDPrefix is the global prefix for request ids.
const RequestIDPrefix = "req_"

// crockford is the ULID alphabet (no I, L, O, U).
const crockford = "0123456789ABCDEFGHJKMNPQRSTVWXYZ"

// NewRequestID returns "req_" + ULID (48-bit unix ms + 80 random bits,
// Crockford base32, 26 uppercase chars). Unique per call.
func NewRequestID() string {
	ms := time.Now().UnixMilli()
	var raw [16]byte
	binary.BigEndian.PutUint16(raw[0:2], uint16(ms>>32))
	binary.BigEndian.PutUint32(raw[2:6], uint32(ms))
	if _, err := crand.Read(raw[6:]); err != nil {
		// crypto/rand never fails on Linux; a zero suffix would only
		// collide within the same millisecond, and the caller's unique
		// request_id is also checked by the log's primary key.
	}
	var out [26]byte
	bits := 0
	for i := range 26 {
		var v byte
		for range 5 {
			v <<= 1
			if bits < 128 {
				v |= (raw[bits/8] >> (7 - bits%8)) & 1
			}
			bits++
		}
		out[i] = crockford[v]
	}
	return RequestIDPrefix + string(out[:])
}
