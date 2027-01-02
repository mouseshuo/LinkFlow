//go:build android && cgo

package activity

/*
#include <stdint.h>
int linkflow_activity(int64_t *values);
*/
import "C"

func readLinks() []link {
	var values [3]C.int64_t
	if C.linkflow_activity(&values[0]) == 0 || values[0] < 0 || values[1] < 0 || values[2] <= 0 {
		return nil
	}
	return []link{{index: 1, generation: uint64(values[2]), rx: uint64(values[0]), tx: uint64(values[1])}}
}
