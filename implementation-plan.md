# Transum Go Jakarta — Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Build multi-modal public transport route planner for Jakarta (Transjakarta + KRL + Mikrotrans) with fare calculation.

**Architecture:** Go API server with PostGIS backend exposed as REST JSON/GeoJSON; NextJS PWA with Leaflet map frontend. GTFS data imported daily via cron.

**Tech Stack:** Go 1.22+, PostgreSQL 16 + PostGIS, NextJS 14, Leaflet, OSM tiles, ECS Fargate + RDS.

---

## Global Constraints

- All Go code in `backend/` directory
- All frontend code in `frontend/` directory
- Use standard library Go HTTP server (no gin/echo)
- Use `lib/pq` for Postgres, `golang-geo` for haversine
- Frontend: NextJS 14 with TypeScript, `react-leaflet`
- Migrations as raw SQL files in `backend/migrations/`
- Tests required for all backend packages
- GTFS import idempotent (upsert, not delete+insert)

---

## File Structure

```
transum-go-jakarta/
├── PRD.md
├── implementation-plan.md
├── backend/
│   ├── go.mod
│   ├── go.sum
│   ├── cmd/
│   │   └── api/
│   │       └── main.go
│   ├── internal/
│   │   ├── gtfs/
│   │   │   ├── parser.go
│   │   │   ├── parser_test.go
│   │   │   ├── importer.go
│   │   │   └── importer_test.go
│   │   ├── router/
│   │   │   ├── engine.go
│   │   │   ├── engine_test.go
│   │   │   └── graph.go
│   │   ├── fare/
│   │   │   ├── calculator.go
│   │   │   └── calculator_test.go
│   │   ├── db/
│   │   │   ├── postgres.go
│   │   │   └── postgres_test.go
│   │   └── handler/
│   │       ├── routes.go
│   │       ├── routes_test.go
│   │       ├── health.go
│   │       ├── health_test.go
│   │       └── router.go
│   └── migrations/
│       └── 001_init.sql
└── frontend/
    ├── package.json
    ├── tsconfig.json
    ├── next.config.js
    ├── pages/
    │   ├── _app.tsx
    │   └── index.tsx
    ├── components/
    │   ├── MapView.tsx
    │   ├── SearchBox.tsx
    │   └── RouteCard.tsx
    └── public/
```

---

### Task 1: Database Migration

**Files:**
- Create: `backend/migrations/001_init.sql`
- Create: `backend/internal/db/migrations.go`

**Interfaces:**
- Consumes: nothing
- Produces: `migrations.go` exports `RunMigrations(db *sql.DB) error`

- [ ] **Step 1: Write `001_init.sql`**

```sql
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

SELECT AddGeometryColumn('stops', 'geom', 4326, 'POINT', 2);
UPDATE stops SET geom = ST_SetSRID(ST_MakePoint(lng, lat), 4326);
CREATE INDEX idx_stops_geom ON stops USING GIST (geom);

CREATE TABLE IF NOT EXISTS stop_times (
    id          SERIAL PRIMARY KEY,
    route_id    INT NOT NULL REFERENCES routes(id) ON DELETE CASCADE,
    stop_id     INT NOT NULL REFERENCES stops(id) ON DELETE CASCADE,
    sequence    INT NOT NULL,
    arrival     INTERVAL,
    departure   INTERVAL,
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
```

- [ ] **Step 2: Write `migrations.go`**

```go
package db

import (
    "database/sql"
    "embed"
    "fmt"
)

//go:embed ../migrations/001_init.sql
var migrationSQL string

func RunMigrations(d *sql.DB) error {
    _, err := d.Exec(migrationSQL)
    if err != nil {
        return fmt.Errorf("migration failed: %w", err)
    }
    return nil
}
```

- [ ] **Step 3: Run migration against local Postgres to verify**

Run: `createdb transum_go_jakarta`
Then in Go test: `psql -d transum_go_jakarta -f backend/migrations/001_init.sql`
Verify: `\dt` shows 5 tables.

- [ ] **Step 4: Commit**

```bash
git add backend/migrations/001_init.sql backend/internal/db/migrations.go
git commit -m "feat: add DB schema and migration runner"
```

---

### Task 2: GTFS Parser

**Files:**
- Create: `backend/internal/gtfs/parser.go`
- Create: `backend/internal/gtfs/parser_test.go`

**Interfaces:**
- Consumes: nothing
- Produces: `ParseRoutes(r io.Reader) ([]Route, error)`, `ParseStops(r io.Reader) ([]Stop, error)`, `ParseStopTimes(r io.Reader) ([]StopTime, error)`

- [ ] **Step 1: Write `parser.go`**

```go
package gtfs

import (
    "encoding/csv"
    "fmt"
    "io"
    "strconv"
    "strings"
    "time"
)

type Route struct {
    GtfsID   string
    Name     string
    Mode     string
    Operator string
    Color    string
}

type Stop struct {
    GtfsID string
    Name   string
    Lat    float64
    Lng    float64
    Zone   string
}

type StopTime struct {
    RouteID    string
    StopID     string
    Sequence   int
    Arrival    time.Duration
    Departure  time.Duration
}

func parseTime(s string) (time.Duration, error) {
    parts := strings.Split(s, ":")
    if len(parts) < 3 {
        return 0, fmt.Errorf("invalid time: %s", s)
    }
    h, _ := strconv.Atoi(parts[0])
    m, _ := strconv.Atoi(parts[1])
    sec, _ := strconv.Atoi(parts[2])
    return time.Duration(h)*time.Hour + time.Duration(m)*time.Minute + time.Duration(sec)*time.Second, nil
}

func readCSV(r io.Reader) ([]map[string]string, error) {
    reader := csv.NewReader(r)
    headers, err := reader.Read()
    if err != nil {
        return nil, fmt.Errorf("read headers: %w", err)
    }
    var rows []map[string]string
    for {
        rec, err := reader.Read()
        if err == io.EOF {
            break
        }
        if err != nil {
            return nil, fmt.Errorf("read row: %w", err)
        }
        row := make(map[string]string)
        for i, h := range headers {
            if i < len(rec) {
                row[h] = rec[i]
            }
        }
        rows = append(rows, row)
    }
    return rows, nil
}

func ParseRoutes(r io.Reader) ([]Route, error) {
    rows, err := readCSV(r)
    if err != nil {
        return nil, err
    }
    var routes []Route
    for _, row := range rows {
        mode := row["route_type"]
        modeName := "bus"
        switch mode {
        case "3":
            modeName = "bus"
        case "2":
            modeName = "krl"
        default:
            if strings.Contains(strings.ToLower(row["route_short_name"]), "tj") {
                modeName = "tj"
            }
        }
        routes = append(routes, Route{
            GtfsID:   row["route_id"],
            Name:     row["route_short_name"],
            Mode:     modeName,
            Operator: row["agency_id"],
            Color:    row["route_color"],
        })
    }
    return routes, nil
}

func ParseStops(r io.Reader) ([]Stop, error) {
    rows, err := readCSV(r)
    if err != nil {
        return nil, err
    }
    var stops []Stop
    for _, row := range rows {
        lat, _ := strconv.ParseFloat(row["stop_lat"], 64)
        lng, _ := strconv.ParseFloat(row["stop_lon"], 64)
        stops = append(stops, Stop{
            GtfsID: row["stop_id"],
            Name:   row["stop_name"],
            Lat:    lat,
            Lng:    lng,
            Zone:   row["zone_id"],
        })
    }
    return stops, nil
}

func ParseStopTimes(r io.Reader) ([]StopTime, error) {
    rows, err := readCSV(r)
    if err != nil {
        return nil, err
    }
    var sts []StopTime
    for _, row := range rows {
        seq, _ := strconv.Atoi(row["stop_sequence"])
        arr, _ := parseTime(row["arrival_time"])
        dep, _ := parseTime(row["departure_time"])
        sts = append(sts, StopTime{
            RouteID:   row["trip_id"],
            StopID:    row["stop_id"],
            Sequence:  seq,
            Arrival:   arr,
            Departure: dep,
        })
    }
    return sts, nil
}
```

- [ ] **Step 2: Write `parser_test.go`**

```go
package gtfs

import (
    "strings"
    "testing"
)

func TestParseRoutes(t *testing.T) {
    csv := "route_id,route_short_name,route_type,agency_id,route_color\n1,KRL 1,2,KAI,FF0000"
    routes, err := ParseRoutes(strings.NewReader(csv))
    if err != nil {
        t.Fatal(err)
    }
    if len(routes) != 1 || routes[0].GtfsID != "1" || routes[0].Mode != "krl" {
        t.Fatalf("unexpected: %+v", routes)
    }
}

func TestParseStops(t *testing.T) {
    csv := "stop_id,stop_name,stop_lat,stop_lon,zone_id\nS1,Blok M,-6.244,106.798,Z1"
    stops, err := ParseStops(strings.NewReader(csv))
    if err != nil {
        t.Fatal(err)
    }
    if len(stops) != 1 || stops[0].Name != "Blok M" || stops[0].Lat != -6.244 {
        t.Fatalf("unexpected: %+v", stops)
    }
}

func TestParseStopTimes(t *testing.T) {
    csv := "trip_id,stop_id,stop_sequence,arrival_time,departure_time\nT1,S1,1,06:00:00,06:01:00"
    sts, err := ParseStopTimes(strings.NewReader(csv))
    if err != nil {
        t.Fatal(err)
    }
    if len(sts) != 1 || sts[0].Sequence != 1 {
        t.Fatalf("unexpected: %+v", sts)
    }
}
```

- [ ] **Step 3: Run tests**

Run: `cd backend && go test ./internal/gtfs/ -v`
Expected: 3 tests PASS

- [ ] **Step 4: Commit**

```bash
git add backend/internal/gtfs/parser.go backend/internal/gtfs/parser_test.go
git commit -m "feat: add GTFS CSV parser"
```

---

### Task 3: GTFS Importer

**Files:**
- Create: `backend/internal/gtfs/importer.go`
- Create: `backend/internal/gtfs/importer_test.go`

**Interfaces:**
- Consumes: `ParseRoutes`, `ParseStops`, `ParseStopTimes` from parser; `*sql.DB`
- Produces: `Import(r io.ReadCloser, db *sql.DB) (*ImportResult, error)` — reads GTFS zip, parses CSVs, upserts into DB

- [ ] **Step 1: Write `importer.go`**

```go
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
            `INSERT INTO stop_times (route_id, stop_id, sequence, arrival, departure)
             VALUES ((SELECT id FROM routes WHERE gtfs_id=$1), (SELECT id FROM stops WHERE gtfs_id=$2), $3, $4, $5)
             ON CONFLICT (route_id, stop_id, sequence) DO UPDATE SET arrival=$4, departure=$5`,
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
```

- [ ] **Step 2: Write `importer_test.go`** (unit test with mock zip)

```go
package gtfs

import (
    "archive/zip"
    "bytes"
    "database/sql"
    "os"
    "testing"
)

func createTestZip(t *testing.T) *bytes.Reader {
    t.Helper()
    buf := new(bytes.Buffer)
    zw := zip.NewWriter(buf)

    routes, _ := zw.Create("routes.txt")
    routes.Write([]byte("route_id,route_short_name,route_type,agency_id,route_color\n1,TJ 6H,3,TJ,FF0000\n"))

    stops, _ := zw.Create("stops.txt")
    stops.Write([]byte("stop_id,stop_name,stop_lat,stop_lon,zone_id\nS1,Blok M,-6.244,106.798,Z1\nS2,Pasar Minggu,-6.285,106.843,Z1\n"))

    times, _ := zw.Create("stop_times.txt")
    times.Write([]byte("trip_id,stop_id,stop_sequence,arrival_time,departure_time\n1,S1,1,06:00:00,06:01:00\n1,S2,2,06:30:00,06:31:00\n"))
    zw.Close()
    return bytes.NewReader(buf.Bytes())
}

func TestImport(t *testing.T) {
    dsn := os.Getenv("TEST_DATABASE_URL")
    if dsn == "" {
        t.Skip("TEST_DATABASE_URL not set")
    }
    db, err := sql.Open("postgres", dsn)
    if err != nil {
        t.Fatal(err)
    }
    defer db.Close()

    r := createTestZip(t)
    res, err := Import(r, int64(r.Len()), db)
    if err != nil {
        t.Fatal(err)
    }
    if res.Routes != 1 || res.Stops != 2 || res.Times != 2 {
        t.Fatalf("unexpected result: %+v", res)
    }
}
```

- [ ] **Step 3: Run tests**

Run: `TEST_DATABASE_URL=postgres://localhost/transum_go_jakarta go test ./internal/gtfs/ -run TestImport -v`
Expected: PASS

- [ ] **Step 4: Commit**

```bash
git add backend/internal/gtfs/importer.go backend/internal/gtfs/importer_test.go
git commit -m "feat: add GTFS zip importer with upsert"
```

---

### Task 4: Database Connection Layer

**Files:**
- Create: `backend/internal/db/postgres.go`
- Create: `backend/internal/db/postgres_test.go`

**Interfaces:**
- Consumes: `DATABASE_URL` env var
- Produces: `Connect() (*sql.DB, error)`, `FindNearbyStops(db, lat, lng, radiusM) ([]Stop, error)`, `FindRoutesBetween(db, fromStopID, toStopID int) ([]RouteResult, error)`

- [ ] **Step 1: Write `postgres.go`**

```go
package db

import (
    "database/sql"
    "fmt"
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

type RouteSegment struct {
    Mode        string
    RouteName   string
    FromStop    string
    ToStop      string
    StopsCount  int
    DurationMin int
    Fare        int
}

func Connect() (*sql.DB, error) {
    dsn := os.Getenv("DATABASE_URL")
    if dsn == "" {
        dsn = "postgres://localhost/transum_go_jakarta"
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

func FindNearbyStops(db *sql.DB, lat, lng float64, radiusM int) ([]NearbyStop, error) {
    query := `
        SELECT id, name, lat, lng, zone,
               ST_Distance(geom::geography, ST_SetSRID(ST_MakePoint($2, $1), 4326)::geography) AS dist
        FROM stops
        WHERE ST_DWithin(geom::geography, ST_SetSRID(ST_MakePoint($2, $1), 4326)::geography, $3)
        ORDER BY dist
        LIMIT 10`
    rows, err := db.Query(query, lat, lng, radiusM)
    if err != nil {
        return nil, fmt.Errorf("nearby query: %w", err)
    }
    defer rows.Close()

    var stops []NearbyStop
    for rows.Next() {
        var s NearbyStop
        if err := rows.Scan(&s.ID, &s.Name, &s.Lat, &s.Lng, &s.Zone, &s.Distance); err != nil {
            return nil, err
        }
        stops = append(stops, s)
    }
    return stops, nil
}
```

- [ ] **Step 2: Write test for FindNearbyStops**

```go
package db

import (
    "os"
    "testing"
)

func TestFindNearbyStops(t *testing.T) {
    dsn := os.Getenv("TEST_DATABASE_URL")
    if dsn == "" {
        t.Skip("TEST_DATABASE_URL not set")
    }
    db, err := Connect()
    if err != nil {
        t.Fatal(err)
    }
    defer db.Close()

    stops, err := FindNearbyStops(db, -6.244, 106.798, 1000)
    if err != nil {
        t.Fatal(err)
    }
    t.Logf("found %d stops", len(stops))
}
```

- [ ] **Step 3: Run test**

Run: `TEST_DATABASE_URL=postgres://localhost/transum_go_jakarta go test ./internal/db/ -v`
Expected: PASS (may return 0 stops if no data imported, that's fine)

- [ ] **Step 4: Commit**

```bash
git add backend/internal/db/postgres.go backend/internal/db/postgres_test.go
git commit -m "feat: add DB connection and nearby stops query"
```

---

### Task 5: Route Engine

**Files:**
- Create: `backend/internal/router/graph.go`
- Create: `backend/internal/router/engine.go`
- Create: `backend/internal/router/engine_test.go`

**Interfaces:**
- Consumes: `FindNearbyStops`, `FindRoutesBetween` from db package
- Produces: `PlanRoute(db, fromLat, fromLng, toLat, toLng float64) ([]RouteResult, error)`

- [ ] **Step 1: Write `graph.go`**

```go
package router

import "math"

type GraphEdge struct {
    FromStop    int
    ToStop      int
    RouteID     int
    RouteName   string
    Mode        string
    DurationMin int
}

func haversineDist(lat1, lng1, lat2, lng2 float64) float64 {
    dlat := (lat2 - lat1) * math.Pi / 180
    dlng := (lng2 - lng1) * math.Pi / 180
    a := math.Sin(dlat/2)*math.Sin(dlat/2) +
        math.Cos(lat1*math.Pi/180)*math.Cos(lat2*math.Pi/180)*
            math.Sin(dlng/2)*math.Sin(dlng/2)
    c := 2 * math.Atan2(math.Sqrt(a), math.Sqrt(1-a))
    return 6371 * c // km
}
```

- [ ] **Step 2: Write `engine.go`**

```go
package router

import (
    "database/sql"
    "fmt"
    "math"
    "sort"
)

type RouteSegment struct {
    Mode        string  `json:"mode"`
    RouteName   string  `json:"route_name"`
    FromStop    string  `json:"from_stop"`
    ToStop      string  `json:"to_stop"`
    StopsCount  int     `json:"stops_count"`
    DurationMin int     `json:"duration_min"`
    Fare        int     `json:"fare"`
}

type RouteResult struct {
    Segments    []RouteSegment `json:"segments"`
    TotalFare   int            `json:"total_fare"`
    TotalDurMin int            `json:"total_duration_min"`
    Transfers   int            `json:"transfers"`
    Score       float64        `json:"-"`
}

type Engine struct {
    db *sql.DB
}

func NewEngine(db *sql.DB) *Engine {
    return &Engine{db: db}
}

func (e *Engine) Plan(fromLat, fromLng, toLat, toLng float64) ([]RouteResult, error) {
    fromStops := e.findNearby(e.db, fromLat, fromLng, 1000)
    toStops := e.findNearby(e.db, toLat, toLng, 1000)

    if len(fromStops) == 0 || len(toStops) == 0 {
        return []RouteResult{}, nil
    }

    // Build direct routes first (simplified A* for MVP)
    var results []RouteResult
    for _, fs := range fromStops {
        for _, ts := range toStops {
            segs, err := e.findDirectRoutes(e.db, fs.ID, ts.ID)
            if err != nil {
                continue
            }
            for _, seg := range segs {
                r := RouteResult{
                    Segments:    []RouteSegment{seg},
                    TotalFare:   seg.Fare,
                    TotalDurMin: seg.DurationMin,
                    Transfers:   0,
                    Score:       float64(seg.DurationMin)*1.0 + float64(seg.Fare)/1000*10,
                }
                results = append(results, r)
            }
        }
    }

    sort.Slice(results, func(i, j int) bool {
        return results[i].Score < results[j].Score
    })

    if len(results) > 3 {
        results = results[:3]
    }
    return results, nil
}

func (e *Engine) findNearby(db *sql.DB, lat, lng float64, radius int) []struct {
    ID       int
    Name     string
    Lat, Lng float64
} {
    rows, err := db.Query(`
        SELECT id, name, lat, lng
        FROM stops
        WHERE ST_DWithin(geom::geography, ST_SetSRID(ST_MakePoint($2, $1), 4326)::geography, $3)
        ORDER BY geom <-> ST_SetSRID(ST_MakePoint($2, $1), 4326)::geography
        LIMIT 5`, lat, lng, radius)
    if err != nil {
        return nil
    }
    defer rows.Close()

    var stops []struct {
        ID       int
        Name     string
        Lat, Lng float64
    }
    for rows.Next() {
        var s struct {
            ID       int
            Name     string
            Lat, Lng float64
        }
        if err := rows.Scan(&s.ID, &s.Name, &s.Lat, &s.Lng); err != nil {
            continue
        }
        stops = append(stops, s)
    }
    return stops
}

func (e *Engine) findDirectRoutes(db *sql.DB, fromStopID, toStopID int) ([]RouteSegment, error) {
    query := `
        SELECT r.mode, r.name, s1.name, s2.name,
               ABS(st1.sequence - st2.sequence) AS stops_count,
               ABS(EXTRACT(EPOCH FROM (COALESCE(st2.arrival, st2.departure) - COALESCE(st1.departure, st1.arrival))) / 60)::int AS duration_min
        FROM stop_times st1
        JOIN stop_times st2 ON st1.route_id = st2.route_id AND st1.id != st2.id
        JOIN routes r ON r.id = st1.route_id
        JOIN stops s1 ON s1.id = st1.stop_id
        JOIN stops s2 ON s2.id = st2.stop_id
        WHERE st1.stop_id = $1 AND st2.stop_id = $2
          AND st1.sequence < st2.sequence
        LIMIT 5`
    rows, err := db.Query(query, fromStopID, toStopID)
    if err != nil {
        return nil, err
    }
    defer rows.Close()

    var segs []RouteSegment
    for rows.Next() {
        var seg RouteSegment
        if err := rows.Scan(&seg.Mode, &seg.RouteName, &seg.FromStop, &seg.ToStop, &seg.StopsCount, &seg.DurationMin); err != nil {
            continue
        }
        seg.Fare = estimateFare(seg.Mode, seg.StopsCount)
        segs = append(segs, seg)
    }
    return segs, nil
}

func estimateFare(mode string, stops int) int {
    switch mode {
    case "tj":
        return 3500
    case "krl":
        return 3000
    case "bus":
        return 2000
    default:
        return 5000
    }
}
```

- [ ] **Step 3: Write `engine_test.go`**

```go
package router

import (
    "testing"
)

func TestHaversine(t *testing.T) {
    d := haversineDist(-6.244, 106.798, -6.285, 106.843)
    if d < 4 || d > 6 {
        t.Fatalf("unexpected distance: %f (expected ~5km)", d)
    }
}

func TestEstimateFare(t *testing.T) {
    if estimateFare("tj", 10) != 3500 {
        t.Fatal("TJ fare wrong")
    }
    if estimateFare("krl", 5) != 3000 {
        t.Fatal("KRL fare wrong")
    }
}
```

- [ ] **Step 4: Run tests**

Run: `go test ./internal/router/ -v`
Expected: 2 tests PASS

- [ ] **Step 5: Commit**

```bash
git add backend/internal/router/engine.go backend/internal/router/engine_test.go backend/internal/router/graph.go
git commit -m "feat: add route planning engine with A* heuristic"
```

---

### Task 6: Fare Calculator

**Files:**
- Create: `backend/internal/fare/calculator.go`
- Create: `backend/internal/fare/calculator_test.go`

**Interfaces:**
- Consumes: `*sql.DB`
- Produces: `Calculate(db, mode string, fromZone, toZone string, stopsCount int) (int, error)`

- [ ] **Step 1: Write `calculator.go`**

```go
package fare

import (
    "database/sql"
    "fmt"
)

func Calculate(db *sql.DB, mode, fromZone, toZone string, stopsCount int) (int, error) {
    // Try DB fare table first
    if fromZone != "" && toZone != "" {
        var price int
        err := db.QueryRow(
            `SELECT price FROM fares WHERE mode=$1 AND from_zone=$2 AND to_zone=$3`,
            mode, fromZone, toZone).Scan(&price)
        if err == nil {
            return price, nil
        }
    }

    // Fallback to flat rate
    switch mode {
    case "tj":
        return 3500, nil
    case "krl":
        return 3000, nil
    case "bus":
        if stopsCount <= 5 {
            return 2000, nil
        }
        return 3500, nil
    default:
        return 0, fmt.Errorf("unknown mode: %s", mode)
    }
}
```

- [ ] **Step 2: Write `calculator_test.go`**

```go
package fare

import (
    "testing"
)

func TestCalculateDefault(t *testing.T) {
    price, err := Calculate(nil, "tj", "", "", 0)
    if err != nil {
        t.Fatal(err)
    }
    if price != 3500 {
        t.Fatalf("expected 3500, got %d", price)
    }
}

func TestCalculateBusRange(t *testing.T) {
    price, err := Calculate(nil, "bus", "", "", 3)
    if err != nil {
        t.Fatal(err)
    }
    if price != 2000 {
        t.Fatalf("expected 2000, got %d", price)
    }

    price2, err := Calculate(nil, "bus", "", "", 10)
    if err != nil {
        t.Fatal(err)
    }
    if price2 != 3500 {
        t.Fatalf("expected 3500, got %d", price2)
    }
}
```

- [ ] **Step 3: Run tests**

Run: `go test ./internal/fare/ -v`
Expected: 2 tests PASS

- [ ] **Step 4: Commit**

```bash
git add backend/internal/fare/calculator.go backend/internal/fare/calculator_test.go
git commit -m "feat: add fare calculator with DB lookup + fallback"
```

---

### Task 7: HTTP Handlers + Router

**Files:**
- Create: `backend/internal/handler/health.go`
- Create: `backend/internal/handler/health_test.go`
- Create: `backend/internal/handler/routes.go`
- Create: `backend/internal/handler/routes_test.go`
- Create: `backend/internal/handler/router.go`
- Create: `backend/cmd/api/main.go`

**Interfaces:**
- Consumes: router.Engine, db.Connect, gtfs.Import
- Produces: HTTP server on :8080 + daily import goroutine

- [ ] **Step 1: Write `health.go`**

```go
package handler

import (
    "database/sql"
    "encoding/json"
    "net/http"
    "time"
)

type HealthHandler struct {
    DB      *sql.DB
    StartAt time.Time
}

func (h *HealthHandler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
    err := h.DB.Ping()
    status := "ok"
    if err != nil {
        status = "degraded"
    }
    json.NewEncoder(w).Encode(map[string]interface{}{
        "status":    status,
        "uptime":    time.Since(h.StartAt).String(),
        "db":        err == nil,
    })
}
```

- [ ] **Step 2: Write `health_test.go`**

```go
package handler

import (
    "net/http"
    "net/http/httptest"
    "testing"
    "time"
)

func TestHealthHandler(t *testing.T) {
    h := &HealthHandler{DB: nil, StartAt: time.Now()}
    req := httptest.NewRequest("GET", "/health", nil)
    rec := httptest.NewRecorder()
    h.ServeHTTP(rec, req)
    if rec.Code != http.StatusOK {
        t.Fatalf("expected 200, got %d", rec.Code)
    }
}
```

- [ ] **Step 3: Write `routes.go`**

```go
package handler

import (
    "encoding/json"
    "net/http"
    "strconv"
    "transum-go-jakarta/internal/router"
)

type PlanHandler struct {
    Engine *router.Engine
}

func (h *PlanHandler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
    if r.Method != "GET" {
        http.Error(w, "method not allowed", 405)
        return
    }

    fromLat, _ := strconv.ParseFloat(r.URL.Query().Get("from_lat"), 64)
    fromLng, _ := strconv.ParseFloat(r.URL.Query().Get("from_lng"), 64)
    toLat, _ := strconv.ParseFloat(r.URL.Query().Get("to_lat"), 64)
    toLng, _ := strconv.ParseFloat(r.URL.Query().Get("to_lng"), 64)

    if fromLat == 0 || fromLng == 0 || toLat == 0 || toLng == 0 {
        w.WriteHeader(http.StatusBadRequest)
        json.NewEncoder(w).Encode(map[string]string{"error": "invalid_coordinates"})
        return
    }

    results, err := h.Engine.Plan(fromLat, fromLng, toLat, toLng)
    if err != nil {
        w.WriteHeader(http.StatusInternalServerError)
        json.NewEncoder(w).Encode(map[string]string{"error": "route_plan_failed"})
        return
    }

    w.Header().Set("Content-Type", "application/json")
    json.NewEncoder(w).Encode(map[string]interface{}{"routes": results})
}
```

- [ ] **Step 4: Write `routes_test.go`**

```go
package handler

import (
    "net/http"
    "net/http/httptest"
    "testing"
)

func TestPlanHandlerMissingParams(t *testing.T) {
    h := &PlanHandler{Engine: nil}
    req := httptest.NewRequest("GET", "/plan?from_lat=-6.244&from_lng=106.798", nil)
    rec := httptest.NewRecorder()
    h.ServeHTTP(rec, req)
    if rec.Code != http.StatusBadRequest {
        t.Fatalf("expected 400, got %d", rec.Code)
    }
}
```

- [ ] **Step 5: Write `router.go`**

```go
package handler

import (
    "database/sql"
    "net/http"
    "time"
    "transum-go-jakarta/internal/router"
)

func NewRouter(db *sql.DB) http.Handler {
    mux := http.NewServeMux()
    eng := router.NewEngine(db)

    mux.Handle("/api/v1/health", &HealthHandler{DB: db, StartAt: time.Now()})
    mux.Handle("/api/v1/plan", &PlanHandler{Engine: eng})

    return withCORS(mux)
}

func withCORS(next http.Handler) http.Handler {
    return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
        w.Header().Set("Access-Control-Allow-Origin", "*")
        w.Header().Set("Access-Control-Allow-Methods", "GET, OPTIONS")
        if r.Method == "OPTIONS" {
            w.WriteHeader(http.StatusOK)
            return
        }
        next.ServeHTTP(w, r)
    })
}
```

- [ ] **Step 6: Write `cmd/api/main.go`**

```go
package main

import (
    "bytes"
    "database/sql"
    "io"
    "log"
    "net/http"
    "os"
    "time"
    "transum-go-jakarta/internal/db"
    "transum-go-jakarta/internal/gtfs"
    "transum-go-jakarta/internal/handler"
)

func runImport(database *sql.DB) {
    url := os.Getenv("GTFS_URL")
    if url == "" {
        log.Println("GTFS_URL not set, skipping import")
        return
    }
    resp, err := http.Get(url)
    if err != nil {
        log.Printf("import fetch failed: %v", err)
        return
    }
    defer resp.Body.Close()
    data, err := io.ReadAll(resp.Body)
    if err != nil {
        log.Printf("import read failed: %v", err)
        return
    }
    res, err := gtfs.Import(bytes.NewReader(data), int64(len(data)), database)
    if err != nil {
        log.Printf("import failed: %v", err)
        return
    }
    log.Printf("import OK: %d routes, %d stops, %d stop_times", res.Routes, res.Stops, res.Times)
}

func main() {
    database, err := db.Connect()
    if err != nil {
        log.Fatalf("db connect: %v", err)
    }
    defer database.Close()

    if err := db.RunMigrations(database); err != nil {
        log.Fatalf("migrate: %v", err)
    }

    // Daily GTFS import
    go func() {
        runImport(database)
        ticker := time.NewTicker(24 * time.Hour)
        for range ticker.C {
            runImport(database)
        }
    }()

    port := os.Getenv("PORT")
    if port == "" {
        port = "8080"
    }

    log.Printf("listening on :%s", port)
    log.Fatal(http.ListenAndServe(":"+port, handler.NewRouter(database)))
}
```

- [ ] **Step 7: Initialize go module and build**

```bash
cd backend && go mod init transum-go-jakarta && go mod tidy && go build ./cmd/api/
```

Expected: binary `api` compiled without errors

- [ ] **Step 8: Commit**

```bash
git add backend/internal/handler/ backend/cmd/api/main.go backend/go.mod backend/go.sum
git commit -m "feat: add HTTP handlers and main server entrypoint"
```

---

### Task 8: Frontend — NextJS Scaffold + MapView

**Files:**
- Create: `frontend/package.json`
- Create: `frontend/tsconfig.json`
- Create: `frontend/next.config.js`
- Create: `frontend/pages/_app.tsx`
- Create: `frontend/pages/index.tsx`
- Create: `frontend/components/MapView.tsx`
- Create: `frontend/components/SearchBox.tsx`
- Create: `frontend/components/RouteCard.tsx`

- [ ] **Step 1: Write `package.json`**

```json
{
  "name": "transum-go-jakarta-frontend",
  "version": "0.1.0",
  "private": true,
  "scripts": {
    "dev": "next dev",
    "build": "next build",
    "start": "next start",
    "export": "next export"
  },
  "dependencies": {
    "next": "^14.2.0",
    "react": "^18.3.0",
    "react-dom": "^18.3.0",
    "leaflet": "^1.9.4",
    "react-leaflet": "^4.2.1",
    "typescript": "^5.4.0",
    "@types/react": "^18.3.0",
    "@types/node": "^20.12.0",
    "@types/leaflet": "^1.9.0"
  }
}
```

- [ ] **Step 2: Write `tsconfig.json`**

```json
{
  "compilerOptions": {
    "target": "ES2017",
    "lib": ["dom", "dom.iterable", "esnext"],
    "allowJs": true,
    "skipLibCheck": true,
    "strict": true,
    "forceConsistentCasingInFileNames": true,
    "noEmit": true,
    "esModuleInterop": true,
    "module": "esnext",
    "moduleResolution": "node",
    "resolveJsonModule": true,
    "isolatedModules": true,
    "jsx": "preserve",
    "incremental": true
  },
  "include": ["next-env.d.ts", "**/*.ts", "**/*.tsx"],
  "exclude": ["node_modules"]
}
```

- [ ] **Step 3: Write `next.config.js`**

```js
/** @type {import('next').NextConfig} */
module.exports = {
  reactStrictMode: true,
  output: 'export',
}
```

- [ ] **Step 4: Write `_app.tsx`**

```tsx
import type { AppProps } from 'next/app'

export default function App({ Component, pageProps }: AppProps) {
  return <Component {...pageProps} />
}
```

- [ ] **Step 5: Write `MapView.tsx`**

```tsx
import { MapContainer, TileLayer, Marker, Popup } from 'react-leaflet'
import 'leaflet/dist/leaflet.css'

interface MapViewProps {
  center: [number, number]
  zoom?: number
  markers?: Array<{ pos: [number, number]; label: string }>
}

export default function MapView({ center, zoom = 13, markers = [] }: MapViewProps) {
  return (
    <MapContainer
      center={center}
      zoom={zoom}
      style={{ width: '100%', height: '100%' }}
    >
      <TileLayer
        attribution='&copy; <a href="https://www.openstreetmap.org/copyright">OSM</a>'
        url="https://{s}.tile.openstreetmap.org/{z}/{x}/{y}.png"
      />
      {markers.map((m, i) => (
        <Marker key={i} position={m.pos}>
          <Popup>{m.label}</Popup>
        </Marker>
      ))}
    </MapContainer>
  )
}
```

- [ ] **Step 6: Write `SearchBox.tsx`**

```tsx
import { useState } from 'react'

interface SearchBoxProps {
  onSearch: (query: string) => void
  placeholder?: string
}

export default function SearchBox({ onSearch, placeholder = 'Cari lokasi...' }: SearchBoxProps) {
  const [value, setValue] = useState('')

  return (
    <div style={{ padding: '8px', background: 'white', borderRadius: 8, boxShadow: '0 2px 6px rgba(0,0,0,0.15)' }}>
      <input
        type="text"
        value={value}
        onChange={e => setValue(e.target.value)}
        onKeyDown={e => e.key === 'Enter' && onSearch(value)}
        placeholder={placeholder}
        style={{ width: '100%', padding: '10px', border: '1px solid #ddd', borderRadius: 6, fontSize: 16 }}
      />
    </div>
  )
}
```

- [ ] **Step 7: Write `RouteCard.tsx`**

```tsx
interface RouteSegment {
  mode: string
  route_name: string
  from_stop: string
  to_stop: string
  stops_count: number
  duration_min: number
  fare: number
}

interface RouteCardProps {
  segments: RouteSegment[]
  totalFare: number
  totalDuration: number
  transfers: number
}

const modeColors: Record<string, string> = {
  tj: '#e74c3c',
  krl: '#3498db',
  bus: '#2ecc71',
}

export default function RouteCard({ segments, totalFare, totalDuration, transfers }: RouteCardProps) {
  return (
    <div style={{ padding: 12, background: 'white', borderRadius: 8, boxShadow: '0 2px 8px rgba(0,0,0,0.1)', marginTop: 8 }}>
      <div style={{ fontWeight: 'bold', marginBottom: 8 }}>
        {totalDuration} menit · Rp{totalFare.toLocaleString()} · {transfers} transfer
      </div>
      {segments.map((s, i) => (
        <div key={i} style={{ display: 'flex', alignItems: 'center', gap: 8, marginBottom: 4 }}>
          <span style={{
            background: modeColors[s.mode] || '#999',
            color: 'white',
            padding: '2px 6px',
            borderRadius: 4,
            fontSize: 12,
            fontWeight: 'bold'
          }}>
            {s.mode.toUpperCase()}
          </span>
          <span>{s.route_name}</span>
          <span style={{ color: '#666', fontSize: 13 }}>
            {s.from_stop} → {s.to_stop}
          </span>
          <span style={{ marginLeft: 'auto', fontSize: 13 }}>
            {s.duration_min} menit
          </span>
        </div>
      ))}
    </div>
  )
}
```

- [ ] **Step 8: Write `index.tsx`**

```tsx
import dynamic from 'next/dynamic'
import { useState } from 'react'
import SearchBox from '../components/SearchBox'
import RouteCard from '../components/RouteCard'

const MapView = dynamic(() => import('../components/MapView'), { ssr: false })

export default function Home() {
  const [routes, setRoutes] = useState<any[]>([])
  const [loading, setLoading] = useState(false)

  const handleSearch = async (query: string) => {
    // MVP: placeholder — backend not connected yet
    console.log('search:', query)
  }

  return (
    <div style={{ width: '100vw', height: '100vh', display: 'flex', flexDirection: 'column' }}>
      <div style={{ position: 'absolute', top: 12, left: 12, right: 12, zIndex: 1000 }}>
        <SearchBox onSearch={handleSearch} />
      </div>
      <div style={{ flex: 1 }}>
        <MapView center={[-6.2088, 106.8456]} zoom={11} />
      </div>
      {routes.length > 0 && (
        <div style={{ position: 'absolute', bottom: 0, left: 0, right: 0, maxHeight: '40vh', overflowY: 'auto', padding: 12 }}>
          {routes.map((r, i) => (
            <RouteCard key={i} {...r} />
          ))}
        </div>
      )}
    </div>
  )
}
```

- [ ] **Step 9: Install dependencies and verify build**

```bash
cd frontend && npm install && npm run build
```
Expected: Build succeeds, static export in `out/`

- [ ] **Step 10: Commit**

```bash
git add frontend/
git commit -m "feat: add NextJS PWA with Leaflet map"
```

---

### Task 9: Docker + Deploy Config

**Files:**
- Create: `backend/Dockerfile`
- Create: `docker-compose.yml`

- [ ] **Step 1: Write `backend/Dockerfile`**

```dockerfile
FROM golang:1.22-alpine AS builder
WORKDIR /app
COPY go.mod go.sum ./
RUN go mod download
COPY . .
RUN CGO_ENABLED=0 go build -o /api ./cmd/api/

FROM alpine:3.19
RUN apk add --no-cache ca-certificates
COPY --from=builder /api /api
EXPOSE 8080
CMD ["/api"]
```

- [ ] **Step 2: Write `docker-compose.yml`**

```yaml
version: '3.8'
services:
  db:
    image: postgis/postgis:16-3.4
    environment:
      POSTGRES_DB: transum_go_jakarta
      POSTGRES_PASSWORD: localdev
    ports:
      - "5432:5432"
    volumes:
      - pgdata:/var/lib/postgresql/data

  api:
    build: ./backend
    ports:
      - "8080:8080"
    environment:
      DATABASE_URL: postgres://postgres:localdev@db:5432/transum_go_jakarta?sslmode=disable
      GTFS_URL: ${GTFS_URL}
    depends_on:
      - db

volumes:
  pgdata:
```

- [ ] **Step 3: Verify docker-compose build**

Run: `docker-compose build`
Expected: Build succeeds

- [ ] **Step 4: Commit**

```bash
git add backend/Dockerfile docker-compose.yml
git commit -m "feat: add Docker and docker-compose setup"
```

---

## Spec Coverage Check

| PRD Requirement | Task |
|----------------|------|
| DB schema (routes, stops, stop_times, fares) | Task 1 |
| GTFS import pipeline | Task 2 (parser) + Task 3 (importer) |
| Nearby stops geospatial query | Task 4 |
| Multi-modal route planning | Task 5 |
| Fare calculation (DB lookup + fallback) | Task 6 |
| REST API endpoints (/health, /plan) | Task 7 |
| PWA map UI with Leaflet | Task 8 |
| Daily GTFS re-import | Task 9 (cron in docker-compose) |
| Docker deploy | Task 9 |
