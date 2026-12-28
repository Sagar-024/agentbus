package queue

// The shape of control's data: one row of meta, written as the file is made. A
// file of another shape is not read. A program the person runs once gives a
// file of 0.7.4 or 0.7.5, which have one shape, this one (tools/upgrade076). An
// older file is of 0.7.3, or, with no such row, from before it.
//
// What changed in 0.7.6 is what the rows mean, not the tables: a harness
// that turns named by itself is no agent, and a command acts with its caller's
// key.

import (
	"database/sql"
	"errors"
	"fmt"
)

// ShapeKey and Shape are the row of meta that says a jobs.db has this shape.
// ShapeBefore is the one the upgrade program takes.
const (
	ShapeKey    = "shape"
	Shape       = "0.7.6"
	ShapeBefore = "0.7.4"
)

var (
	// ErrNotUpgraded: the file is of ShapeBefore.
	ErrNotUpgraded = errors.New("queue: the data is of " + ShapeBefore)
	// ErrTooOld: the file is from before ShapeBefore.
	ErrTooOld = errors.New("queue: the data is from before " + ShapeBefore)
	// ErrOtherShape: the file names a shape this build does not know, such as
	// a later release's.
	ErrOtherShape = errors.New("queue: the data is of a release this one does not know")
)

// CheckShape says which of these errors holds for the file at path, which is
// there, or nil. It changes nothing.
func CheckShape(path string) error {
	db, err := OpenFile(path, true)
	if err != nil {
		return err
	}
	defer db.Close()
	_, err = shapeOf(db)
	return err
}

// shapeOf says whether the file is empty, or why it is not of this shape.
func shapeOf(db rowReader) (empty bool, err error) {
	var tables, hasMeta int
	if err := db.QueryRow(`SELECT COUNT(*), COUNT(*) FILTER (WHERE name = 'meta') FROM sqlite_master WHERE type = 'table'`).Scan(&tables, &hasMeta); err != nil {
		return false, fmt.Errorf("queue: read tables: %w", err)
	}
	if tables == 0 {
		return true, nil
	}
	var v string
	if hasMeta > 0 {
		if err := db.QueryRow(`SELECT value FROM meta WHERE key = ?`, ShapeKey).Scan(&v); err != nil && !errors.Is(err, sql.ErrNoRows) {
			return false, fmt.Errorf("queue: read meta: %w", err)
		}
	}
	switch v {
	case Shape:
		return false, nil
	case ShapeBefore:
		return false, ErrNotUpgraded
	case "", "0.7.3":
		return false, ErrTooOld
	}
	return false, ErrOtherShape
}

// shape marks an empty file as one of this shape, before any other table is
// made, and refuses one of another shape.
func shape(db *sql.DB) error {
	tx, err := db.Begin()
	if err != nil {
		return fmt.Errorf("queue: read tables: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	empty, err := shapeOf(tx)
	if err != nil || !empty {
		return err
	}
	if _, err := tx.Exec(`CREATE TABLE meta (key TEXT PRIMARY KEY, value TEXT NOT NULL)`); err != nil {
		return fmt.Errorf("queue: create tables: %w", err)
	}
	if _, err := tx.Exec(`INSERT INTO meta(key, value) VALUES (?, ?)`, ShapeKey, Shape); err != nil {
		return fmt.Errorf("queue: write meta: %w", err)
	}
	return tx.Commit()
}
