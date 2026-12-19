package brand

import "os"

// LookupEnv preserves explicitly empty values to allow opt-outs.
func LookupEnv(key string) (string, bool) {
	if value, ok := os.LookupEnv("REVIEWRABBIT_" + key); ok {
		return value, true
	}
	return os.LookupEnv("REVIEWHATCH_" + key)
}
