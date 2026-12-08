//go:build cgo

package main

/*
#include <stdlib.h>
*/
import "C"

import (
	"encoding/json"
	"unsafe"
)

func failure(code, message string) []byte {
	body, _ := json.Marshal(map[string]any{"error": map[string]string{"code": code, "message": message}})
	return body
}

// returnedString contains panics at the ABI boundary. Every returned pointer
// belongs to the caller and must be released with GopurrFree, even on errors.
func returnedString(fn func() []byte) (result *C.char) {
	defer func() {
		if recover() != nil {
			result = C.CString(string(failure("internal", "The native engine call failed")))
		}
	}()
	return C.CString(string(fn()))
}

//export GopurrFree
func GopurrFree(value *C.char) { C.free(unsafe.Pointer(value)) }
