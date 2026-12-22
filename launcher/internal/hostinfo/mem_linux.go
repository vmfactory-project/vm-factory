package hostinfo

import (
	"bufio"
	"os"
	"strconv"
	"strings"
)

func totalMemoryMB() int64 { return meminfo("MemTotal:") }

// availMemoryMB : mémoire réellement disponible (MemAvailable : libre + cache récupérable).
func availMemoryMB() int64 { return meminfo("MemAvailable:") }

func meminfo(key string) int64 {
	f, err := os.Open("/proc/meminfo")
	if err != nil {
		return 0
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		if fs := strings.Fields(sc.Text()); len(fs) >= 2 && fs[0] == key {
			kb, _ := strconv.ParseInt(fs[1], 10, 64)
			return kb / 1024
		}
	}
	return 0
}
