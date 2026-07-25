package db

import (
	"database/sql"
	"fmt"
	"math"
	"os"

	_ "github.com/lib/pq"
)

type NearbyStop struct {
	ID       int
	Name     string
	Lat      float64
	Lng      float64
	Zone     string
	Distance float64
}

func Connect() (*sql.DB, error) {
	dsn := os.Getenv("DATABASE_URL")
	if dsn == "" {
		dsn = "postgres://localhost/transum_go_jakarta?sslmode=disable"
	}
	db, err := sql.Open("postgres", dsn)
	if err != nil {
		return nil, fmt.Errorf("open db: %w", err)
	}
	if err := db.Ping(); err != nil {
		return nil, fmt.Errorf("ping db: %w", err)
	}
	return db, nil
}

func haversine(lat1, lng1, lat2, lng2 float64) float64 {
	dLat := (lat2 - lat1) * math.Pi / 180
	dLng := (lng2 - lng1) * math.Pi / 180
	a := math.Sin(dLat/2)*math.Sin(dLat/2) +
		math.Cos(lat1*math.Pi/180)*math.Cos(lat2*math.Pi/180)*
			math.Sin(dLng/2)*math.Sin(dLng/2)
	return 6371 * 2 * math.Atan2(math.Sqrt(a), math.Sqrt(1-a))
}

func FindNearbyStops(db *sql.DB, lat, lng float64, radiusM int) ([]NearbyStop, error) {
	// Bounding box filter + haversine
	latDelta := float64(radiusM) / 111320.0
	lngDelta := float64(radiusM) / (111320.0 * math.Cos(lat*math.Pi/180))

	rows, err := db.Query(
		`SELECT id, name, lat, lng, zone FROM stops
		 WHERE lat BETWEEN $1 AND $2
		 AND lng BETWEEN $3 AND $4`,
		lat-latDelta, lat+latDelta, lng-lngDelta, lng+lngDelta)
	if err != nil {
		return nil, fmt.Errorf("nearby query: %w", err)
	}
	defer rows.Close()

	var stops []NearbyStop
	for rows.Next() {
		var s NearbyStop
		if err := rows.Scan(&s.ID, &s.Name, &s.Lat, &s.Lng, &s.Zone); err != nil {
			continue
		}
		s.Distance = haversine(lat, lng, s.Lat, s.Lng) * 1000
		if s.Distance <= float64(radiusM) {
			stops = append(stops, s)
		}
	}
	return stops, nil
}
