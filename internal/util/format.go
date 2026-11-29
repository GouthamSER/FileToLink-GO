// Package util holds small formatting helpers shared by the bot and web layers.
package util

import (
	"fmt"
	"strings"
)

// HumanBytes formats sizes like "1.50 GiB" (used in links / web pages).
func HumanBytes(size int64) string {
	if size <= 0 {
		return "0 B"
	}
	units := []string{"B", "KiB", "MiB", "GiB", "TiB", "PiB"}
	f, n := float64(size), 0
	for f >= 1024 && n < len(units)-1 {
		f /= 1024
		n++
	}
	if n == 0 {
		return fmt.Sprintf("%d %s", int64(f), units[0])
	}
	return fmt.Sprintf("%.2f %s", f, units[n])
}

// HumanBytesShort formats sizes like "1.50 GB" (used by /stats).
func HumanBytesShort(size uint64) string {
	if size == 0 {
		return "0 B"
	}
	units := []string{"B", "KB", "MB", "GB", "TB"}
	f, n := float64(size), 0
	for f > 1024 && n < len(units)-1 {
		f /= 1024
		n++
	}
	return fmt.Sprintf("%.2f %s", f, units[n])
}

// ReadableTime formats seconds like "1d 2h 3m 4s" (used by /stats, /ping).
func ReadableTime(sec int64) string {
	var parts []string
	for _, p := range []struct {
		n string
		s int64
	}{{"d", 86400}, {"h", 3600}, {"m", 60}, {"s", 1}} {
		if sec >= p.s {
			parts = append(parts, fmt.Sprintf("%d%s", sec/p.s, p.n))
			sec %= p.s
		}
	}
	if len(parts) == 0 {
		return "0s"
	}
	return strings.Join(parts, " ")
}

// WebUptime formats uptime for the home page (port of get_readable_time).
func WebUptime(seconds int64) string {
	var list []int64
	suffix := []string{"s", "m", "h", " days"}
	for count := 0; count < 4; count++ {
		var rem, res int64
		if count < 2 {
			rem, res = seconds/60, seconds%60
		} else {
			rem, res = seconds/24, seconds%24
		}
		if seconds == 0 && rem == 0 {
			break
		}
		list = append(list, res)
		seconds = rem
	}
	strs := make([]string, len(list))
	for i, v := range list {
		strs[i] = fmt.Sprintf("%d%s", v, suffix[i])
	}
	out := ""
	if len(strs) == 4 {
		out += strs[3] + ", "
		strs = strs[:3]
	}
	for i, j := 0, len(strs)-1; i < j; i, j = i+1, j-1 {
		strs[i], strs[j] = strs[j], strs[i]
	}
	return out + strings.Join(strs, ": ")
}
