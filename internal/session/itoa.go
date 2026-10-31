package session

import "strconv"

func itoa(v uint32) string   { return strconv.FormatUint(uint64(v), 10) }
func itoa64(v uint64) string { return strconv.FormatUint(v, 10) }
