package main

/*
#cgo LDFLAGS: -lsqlite3
#include <stdlib.h>
#include <sqlite3.h>
*/
import "C"
import (
	"errors"
	"unsafe"
)

type database struct{ handle *C.sqlite3 }

func readOnlyDB(path string) (*database, error) {
	name := C.CString(path)
	defer C.free(unsafe.Pointer(name))
	db := &database{}
	if C.sqlite3_open_v2(name, &db.handle, C.SQLITE_OPEN_READONLY, nil) != 0 {
		db.close()
		return nil, errors.New("无法打开用量数据库")
	}
	return db, nil
}
func openDB(path string) (*database, error) {
	name := C.CString(path)
	defer C.free(unsafe.Pointer(name))
	db := &database{}
	if C.sqlite3_open(name, &db.handle) != 0 {
		db.close()
		return nil, errors.New("无法打开用量数据库")
	}
	return db, nil
}
func (db *database) close() { C.sqlite3_close(db.handle) }
func (db *database) query(sql string, value []byte) ([]byte, error) {
	text := C.CString(sql)
	defer C.free(unsafe.Pointer(text))
	var st *C.sqlite3_stmt
	if C.sqlite3_prepare_v2(db.handle, text, -1, &st, nil) != 0 {
		return nil, errors.New("缓存查询失败")
	}
	defer C.sqlite3_finalize(st)
	if value != nil {
		data := C.CBytes(value)
		if C.sqlite3_bind_blob(st, 1, data, C.int(len(value)), (*[0]byte)(C.free)) != 0 {
			return nil, errors.New("缓存参数错误")
		}
	}
	switch C.sqlite3_step(st) {
	case C.SQLITE_DONE:
		return nil, nil
	case C.SQLITE_ROW:
		return C.GoBytes(C.sqlite3_column_blob(st, 0), C.sqlite3_column_bytes(st, 0)), nil
	default:
		return nil, errors.New("缓存忙或不可写")
	}
}
