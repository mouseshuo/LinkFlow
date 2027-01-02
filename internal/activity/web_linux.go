//go:build linux && !android

package activity

import "os"

func webDemand() bool {
	return (procWebTable("/proc/net/tcp") | procWebTable("/proc/net/tcp6")).allowed()
}

func procWebTable(path string) webSignals {
	file, err := os.Open(path)
	if err != nil {
		return incompleteTable
	}
	defer file.Close()
	return webRows(file, procWebRow)
}
