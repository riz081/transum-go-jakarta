package gtfs

import (
	"archive/zip"
	"database/sql"
	"fmt"
	"io"
	"strings"
)

type ImportResult struct {
	Routes int
	Stops  int
	Times  int
}

func Import(r io.ReaderAt, size int64, db *sql.DB) (*ImportResult, error) {
	zr, err := zip.NewReader(r, size)
	if err != nil {
		return nil, fmt.Errorf("open zip: %w", err)
	}

	var routes []Route
	var stops []Stop
	var sts []StopTime

	for _, f := range zr.File {
		rc, err := f.Open()
		if err != nil {
			return nil, fmt.Errorf("open %s: %w", f.Name, err)
		}
		switch {
		case strings.HasSuffix(f.Name, "routes.txt"):
			routes, err = ParseRoutes(rc)
		case strings.HasSuffix(f.Name, "stops.txt"):
			stops, err = ParseStops(rc)
		case strings.HasSuffix(f.Name, "stop_times.txt"):
			sts, err = ParseStopTimes(rc)
		}
		rc.Close()
		if err != nil {
			return nil, fmt.Errorf("parse %s: %w", f.Name, err)
		}
	}

	tx, err := db.Begin()
	if err != nil {
		return nil, fmt.Errorf("begin tx: %w", err)
	}
	defer tx.Rollback()

	for _, r := range routes {
		_, err := tx.Exec(
			`INSERT INTO routes (gtfs_id, name, mode, operator, color)
             VALUES ($1, $2, $3, $4, $5)
             ON CONFLICT (gtfs_id) DO UPDATE SET name=$2, mode=$3, operator=$4, color=$5`,
			r.GtfsID, r.Name, r.Mode, r.Operator, r.Color)
		if err != nil {
			return nil, fmt.Errorf("upsert route: %w", err)
		}
	}

	for _, s := range stops {
		_, err := tx.Exec(
			`INSERT INTO stops (gtfs_id, name, lat, lng, zone)
             VALUES ($1, $2, $3, $4, $5)
             ON CONFLICT (gtfs_id) DO UPDATE SET name=$2, lat=$3, lng=$4, zone=$5`,
			s.GtfsID, s.Name, s.Lat, s.Lng, s.Zone)
		if err != nil {
			return nil, fmt.Errorf("upsert stop: %w", err)
		}
	}

	for _, st := range sts {
		_, err := tx.Exec(
			`INSERT INTO stop_times (route_id, stop_id, sequence, arrival_sec, departure_sec)
             VALUES ((SELECT id FROM routes WHERE gtfs_id=$1), (SELECT id FROM stops WHERE gtfs_id=$2), $3, $4, $5)
 			 ON CONFLICT (route_id, stop_id, sequence) DO UPDATE SET arrival_sec=$4, departure_sec=$5`,
			st.RouteID, st.StopID, st.Sequence, st.Arrival, st.Departure)
		if err != nil {
			return nil, fmt.Errorf("upsert stop_time: %w", err)
		}
	}

	if err := tx.Commit(); err != nil {
		return nil, fmt.Errorf("commit: %w", err)
	}

	res := &ImportResult{Routes: len(routes), Stops: len(stops), Times: len(sts)}
	_, err = db.Exec(
		`INSERT INTO import_log (status, routes_count, stops_count) VALUES ('success', $1, $2)`,
		res.Routes, res.Stops)
	return res, err
}
