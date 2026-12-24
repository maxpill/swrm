package search

import "runtime"

// scanWorkers bounds concurrent transcript parsing, matching the session
// scanner's cap for the same reason: this is IO-bound with a decode tail,
// and more goroutines just thrash the page cache.
func scanWorkers() int { return min(runtime.NumCPU(), 8) }
