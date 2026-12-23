package main

import (
	"database/sql"
	"dkst/room/internal/webhooklog"
	"flag"
	"fmt"
	"log"
	_ "modernc.org/sqlite"
	"net/url"
	"os"
	"path/filepath"
)

func main() {
	dir := os.Getenv("DKST_DATA")
	if dir == "" {
		base, err := os.UserConfigDir()
		if err != nil {
			log.Fatal(err)
		}
		dir = filepath.Join(base, "DKST Agent Room")
	}
	path := flag.String("db", filepath.Join(dir, "room.db"), "Agent Room database")
	id := flag.Int("id", 52, "request ID")
	flag.Parse()
	abs, err := filepath.Abs(*path)
	if err != nil {
		log.Fatal(err)
	}
	p := filepath.ToSlash(abs)
	if p[0] != '/' {
		p = "/" + p
	}
	uri := url.URL{Scheme: "file", Path: p, RawQuery: "mode=ro"}
	db, err := sql.Open("sqlite", uri.String())
	if err != nil {
		log.Fatal(err)
	}
	defer db.Close()
	tx, err := db.Begin()
	if err != nil {
		log.Fatal(err)
	}
	defer tx.Rollback()
	report, err := webhooklog.Report(tx, *id)
	if err != nil {
		log.Fatal(err)
	}
	fmt.Print(report)
}
