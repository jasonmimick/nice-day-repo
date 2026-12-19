// SPDX-License-Identifier: Apache-2.0

// Package redact keeps secrets out of logs, errors and JSON.
//
// Frozen contract. Owner: builder A.
//
// Hold every token, key, cookie, client secret, SAML assertion and webhook secret
// in a Secret. Its String, GoString, MarshalJSON and LogValue all return
// "[redacted]"; call Reveal only at the point of use.
package redact

import "log/slog"

const mask = "[redacted]"

// Secret is a string that does not print.
type Secret string

func (Secret) String() string               { return mask }
func (Secret) GoString() string             { return mask }
func (Secret) MarshalJSON() ([]byte, error) { return []byte(`"` + mask + `"`), nil }
func (Secret) LogValue() slog.Value         { return slog.StringValue(mask) }
func (s Secret) Reveal() string             { return string(s) }
func (s Secret) Empty() bool                { return s == "" }
