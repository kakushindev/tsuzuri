package main

// ru_maxrss is bytes on macOS.
func maxRSSMiB(v int64) float64 { return float64(v) / (1 << 20) }
