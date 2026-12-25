// SPDX-FileCopyrightText: 2026 The devantler-tech Authors and The Crossplane Authors
//
// SPDX-License-Identifier: Apache-2.0

// Command fake-api serves the tests' fake Umami on port 8000, so
// that hack/first-use.sh can try the examples in a cluster without an account.
package main

import (
	"log"
	"net/http"
	"time"

	"github.com/devantler-tech/provider-umami/internal/clients/umami/umamitest"
)

func main() {
	server := &http.Server{
		Addr:              ":8000",
		Handler:           umamitest.Handler(),
		ReadHeaderTimeout: 10 * time.Second,
	}
	log.Fatal(server.ListenAndServe())
}
