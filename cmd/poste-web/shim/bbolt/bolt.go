// Package bbolt stands in for go.etcd.io/bbolt in the browser demo, which
// has no file system to keep a database in. Open always fails.
package bbolt

import (
	"errors"
	"os"
	"time"
)

var errNoDatabase = errors.New("no database in the browser demo")

type Options struct{ Timeout time.Duration }

type DB struct{}

type Tx struct{}

type Bucket struct{}

func Open(string, os.FileMode, *Options) (*DB, error) { return nil, errNoDatabase }

func (*DB) Close() error                 { return nil }
func (*DB) Update(func(*Tx) error) error { return errNoDatabase }
func (*DB) View(func(*Tx) error) error   { return errNoDatabase }

func (*Tx) Bucket([]byte) *Bucket                           { return nil }
func (*Tx) CreateBucketIfNotExists([]byte) (*Bucket, error) { return nil, errNoDatabase }

func (*Bucket) Get([]byte) []byte                     { return nil }
func (*Bucket) Put([]byte, []byte) error              { return errNoDatabase }
func (*Bucket) Delete([]byte) error                   { return errNoDatabase }
func (*Bucket) NextSequence() (uint64, error)         { return 0, errNoDatabase }
func (*Bucket) ForEach(func(k, v []byte) error) error { return errNoDatabase }
