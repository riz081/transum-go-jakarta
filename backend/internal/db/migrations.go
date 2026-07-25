package db

import (
	"database/sql"
	"fmt"
)

const migrationSQL = `
CREATE TABLE IF NOT EXISTS routes (
    id          SERIAL PRIMARY KEY,
    gtfs_id     VARCHAR(50) UNIQUE NOT NULL,
    name        VARCHAR(200) NOT NULL,
    mode        VARCHAR(20) NOT NULL CHECK (mode IN ('tj', 'krl', 'bus', 'mikrotrans')),
    operator    VARCHAR(100),
    color       VARCHAR(7),
    created_at  TIMESTAMP DEFAULT NOW()
);

CREATE TABLE IF NOT EXISTS stops (
    id          SERIAL PRIMARY KEY,
    gtfs_id     VARCHAR(50) UNIQUE NOT NULL,
    name        VARCHAR(200) NOT NULL,
    lat         DECIMAL(10,7) NOT NULL,
    lng         DECIMAL(10,7) NOT NULL,
    zone        VARCHAR(50)
);

CREATE INDEX IF NOT EXISTS idx_stops_lat_lng ON stops (lat, lng);

CREATE TABLE IF NOT EXISTS stop_times (
    id          SERIAL PRIMARY KEY,
    route_id    INT NOT NULL REFERENCES routes(id) ON DELETE CASCADE,
    stop_id     INT NOT NULL REFERENCES stops(id) ON DELETE CASCADE,
    sequence    INT NOT NULL,
    arrival_sec   INT DEFAULT 0,
    departure_sec INT DEFAULT 0,
    UNIQUE(route_id, stop_id, sequence)
);

CREATE TABLE IF NOT EXISTS fares (
    id          SERIAL PRIMARY KEY,
    mode        VARCHAR(20) NOT NULL,
    from_zone   VARCHAR(50),
    to_zone     VARCHAR(50),
    price       INT NOT NULL,
    description VARCHAR(255)
);

CREATE TABLE IF NOT EXISTS import_log (
    id          SERIAL PRIMARY KEY,
    imported_at TIMESTAMP DEFAULT NOW(),
    status      VARCHAR(20) NOT NULL,
    routes_count INT DEFAULT 0,
    stops_count  INT DEFAULT 0,
    error_msg   TEXT
);
`

func RunMigrations(db *sql.DB) error {
	_, err := db.Exec(migrationSQL)
	if err != nil {
		return fmt.Errorf("migration failed: %w", err)
	}
	return nil
}
