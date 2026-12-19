// SPDX-License-Identifier: Apache-2.0

// Package stripe implements billing.Provider with a metered price per active
// node. Stub until keys exist; keys come from cloud.Secrets ("stripe/api-key",
// "stripe/webhook-secret"). Owner: builder A. Only this package may import
// github.com/stripe/stripe-go (D-11).
package stripe
