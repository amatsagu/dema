package dema

import (
	"database/sql/driver"
	"strconv"
	"sync"
)

type execScratch struct {
	args []driver.NamedValue
	dest []driver.Value
}

var execScratchPool = sync.Pool{
	New: func() any {
		return &execScratch{
			args: make([]driver.NamedValue, 0, 16),
			dest: make([]driver.Value, 0, 16),
		}
	},
}

func getExecScratch() *execScratch {
	return execScratchPool.Get().(*execScratch)
}

func putExecScratch(s *execScratch) {
	if cap(s.args) > 1024 || cap(s.dest) > 256 {
		return
	}
	clear(s.args)
	s.args = s.args[:0]
	clear(s.dest)
	s.dest = s.dest[:0]
	execScratchPool.Put(s)
}

func (s *execScratch) ensureDest(n int) []driver.Value {
	if cap(s.dest) < n {
		s.dest = make([]driver.Value, n)
	} else {
		s.dest = s.dest[:n]
	}
	return s.dest
}

func (s *execScratch) resetArgsCap(n int) []driver.NamedValue {
	if cap(s.args) < n {
		s.args = make([]driver.NamedValue, n)
	} else {
		s.args = s.args[:n]
	}
	return s.args
}

func appendNamedArg(args []driver.NamedValue, val any) []driver.NamedValue {
	return append(args, driver.NamedValue{
		Ordinal: len(args) + 1,
		Value:   val,
	})
}

type queryBuffer struct {
	buf []byte
}

func (b *queryBuffer) WriteString(s string) {
	b.buf = append(b.buf, s...)
}

func (b *queryBuffer) WriteInt(n int) {
	b.buf = strconv.AppendInt(b.buf, int64(n), 10)
}

func (b *queryBuffer) Bytes() []byte {
	return b.buf
}

func (b *queryBuffer) Reset() {
	b.buf = b.buf[:0]
}

var qbPool = sync.Pool{
	New: func() any {
		return &queryBuffer{buf: make([]byte, 0, 512)}
	},
}

func getQueryBuffer() *queryBuffer {
	qb := qbPool.Get().(*queryBuffer)
	qb.Reset()
	return qb
}

func putQueryBuffer(qb *queryBuffer) {
	if cap(qb.buf) > 65536 {
		return
	}
	qbPool.Put(qb)
}
