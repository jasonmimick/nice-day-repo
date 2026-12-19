// SPDX-License-Identifier: Apache-2.0

// Package awsmarketplace implements billing.Provider for an AWS Marketplace SaaS
// listing: ResolveCustomer on fulfillment, SNS entitlement notifications, and
// hourly BatchMeterUsage with dimension "active_node". Owner: builder A
// (SDK calls may live in internal/cloud/aws if B prefers; agree in PR).
package awsmarketplace
