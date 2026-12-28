package main

import (
	"errors"
	"runtime"
	"syscall"
	"unsafe"
)

var sqlite = syscall.NewLazyDLL("winsqlite3.dll")
var copyBlob = syscall.NewLazyDLL("kernel32.dll").NewProc("RtlMoveMemory")

type database struct{ handle uintptr }

func readOnlyDB(path string) (*database, error) {
	if sqlite.Load() != nil {
		return nil, errors.New("缺少系统 SQLite")
	}
	name, err := syscall.BytePtrFromString(path)
	if err != nil {
		return nil, err
	}
	db := &database{}
	rc, _, _ := sqlite.NewProc("sqlite3_open_v2").Call(uintptr(unsafe.Pointer(name)), uintptr(unsafe.Pointer(&db.handle)), 1, 0)
	if rc != 0 {
		db.close()
		return nil, errors.New("无法打开用量数据库")
	}
	return db, nil
}
func openDB(path string) (*database, error) {
	if sqlite.Load() != nil {
		return nil, errors.New("缺少系统 SQLite")
	}
	name, err := syscall.UTF16PtrFromString(path)
	if err != nil {
		return nil, err
	}
	db := &database{}
	rc, _, _ := sqlite.NewProc("sqlite3_open16").Call(uintptr(unsafe.Pointer(name)), uintptr(unsafe.Pointer(&db.handle)))
	if rc != 0 {
		db.close()
		return nil, errors.New("无法打开用量数据库")
	}
	return db, nil
}
func (db *database) close() { sqlite.NewProc("sqlite3_close").Call(db.handle) }
func (db *database) query(sql string, value []byte) ([]byte, error) {
	text, err := syscall.BytePtrFromString(sql)
	if err != nil {
		return nil, err
	}
	var st uintptr
	rc, _, _ := sqlite.NewProc("sqlite3_prepare_v2").Call(db.handle, uintptr(unsafe.Pointer(text)), ^uintptr(0), uintptr(unsafe.Pointer(&st)), 0)
	if rc != 0 {
		return nil, errors.New("缓存查询失败")
	}
	defer sqlite.NewProc("sqlite3_finalize").Call(st)
	if len(value) > 0 {
		rc, _, _ = sqlite.NewProc("sqlite3_bind_blob").Call(st, 1, uintptr(unsafe.Pointer(&value[0])), uintptr(len(value)), ^uintptr(0))
		runtime.KeepAlive(value)
		if rc != 0 {
			return nil, errors.New("缓存参数错误")
		}
	}
	rc, _, _ = sqlite.NewProc("sqlite3_step").Call(st)
	switch rc {
	case 101:
		return nil, nil
	case 100:
		address, _, _ := sqlite.NewProc("sqlite3_column_blob").Call(st, 0)
		n, _, _ := sqlite.NewProc("sqlite3_column_bytes").Call(st, 0)
		if address == 0 || n == 0 {
			return nil, errors.New("空缓存记录")
		}
		// SQLite 持有指针直到 finalize，先复制到 Go 管理的内存。
		data := make([]byte, int(n))
		copyBlob.Call(uintptr(unsafe.Pointer(&data[0])), address, n)
		return data, nil
	default:
		return nil, errors.New("缓存忙或不可写")
	}
}
