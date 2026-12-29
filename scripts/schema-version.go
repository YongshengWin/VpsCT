//go:build ignore

// Prints the highest database schema version this source tree supports.
// Release packaging records it as SCHEMA_VERSION for the installer preflight.
package main

import (
	"fmt"

	"ctlvps/internal/store"
)

func main() { fmt.Println(store.SupportedSchemaVersion()) }
