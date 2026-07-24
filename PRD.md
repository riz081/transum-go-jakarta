# PRD: Transum Go Jakarta

## 1. Product Overview

Mobile-first PWA helps Jakarta commuters find optimal public transport routes across modes (Transjakarta, KRL, Mikrotrans) with real-time cost estimation and live vehicle tracking.

## 2. Goals

- Single interface for multi-modal route planning
- Accurate fare breakdown per trip
- Real-time vehicle positions where available
- Minimal input: just start & destination

## 3. Non-Goals (Phase 1)

- No payment/gate integration
- No ride-hailing booking (Gojek/Grab)
- No account/auth system
- No offline maps

## 4. Target Users

- Daily Jabodetabek commuters
- Jakarta visitors unfamiliar with transum
- Students (origin example: Ciputat → SAE Pejaten)

## 5. Success Metrics

- Route response < 2s
- Fare accuracy within 10% of actual
- PWA loads under 3s on 4G

---

# Tech Stack

| Layer | Choice | Reason |
|-------|--------|--------|
| Backend | Go | Concurrency for real-time, binary deploy, low resource |
| Frontend | NextJS + Leaflet | PWA via service worker, free map tiles |
| Database | PostgreSQL + PostGIS | Spatial queries, GTFS-native |
| Deploy | AWS (ECS/RDS) | Scalability, managed PostGIS |
| Map tiles | OpenStreetMap (free tier) | No API key cost for PWA phase |

---

# Data Schema

```sql
-- Transport modes
CREATE TABLE routes (
    id          SERIAL PRIMARY KEY,
    gtfs_id     VARCHAR(50) UNIQUE,
    name        VARCHAR(200) NOT NULL,
    mode        VARCHAR(20) NOT NULL CHECK (mode IN ('tj', 'krl', 'bus', 'mikrotrans')),
    operator    VARCHAR(100),
    color       VARCHAR(7),
    created_at  TIMESTAMP DEFAULT NOW()
);

-- Stops with geolocation
CREATE TABLE stops (
    id          SERIAL PRIMARY KEY,
    gtfs_id     VARCHAR(50) UNIQUE,
    name        VARCHAR(200) NOT NULL,
    lat         DECIMAL(10,7) NOT NULL,
    lng         DECIMAL(10,7) NOT NULL,
    zone        VARCHAR(50),
    geom        GEOGRAPHY(Point, 4326) GENERATED ALWAYS AS (ST_SetSRID(ST_MakePoint(lng, lat), 4326)::geography) STORED
);

CREATE INDEX idx_stops_geom ON stops USING GIST (geom);

-- Route-stop sequence (GTFS stop_times)
CREATE TABLE stop_times (
    id          SERIAL PRIMARY KEY,
    route_id    INT REFERENCES routes(id),
    stop_id     INT REFERENCES stops(id),
    sequence    INT NOT NULL,
    arrival     INTERVAL,
    departure   INTERVAL,
    UNIQUE(route_id, stop_id, sequence)
);

-- Fare rules
CREATE TABLE fares (
    id          SERIAL PRIMARY KEY,
    mode        VARCHAR(20) NOT NULL,
    from_zone   VARCHAR(50),
    to_zone     VARCHAR(50),
    price       INT NOT NULL, -- in IDR
    description VARCHAR(255)
);
```

---

# Architecture

```
┌─────────────────────────────────────────────────────┐
│                   NextJS PWA                         │
│  ┌──────────┐   ┌──────────┐   ┌────────────────┐   │
│  │ Map View  │   │ Search   │   │ Route Detail    │   │
│  │ (Leaflet) │   │ (Geocoder)│   │ + Fare Card    │   │
│  └──────────┘   └──────────┘   └────────────────┘   │
└──────────────────────┬──────────────────────────────┘
                       │ HTTP/JSON
┌──────────────────────▼──────────────────────────────┐
│                 Go API Server (:8080)                 │
│                                                      │
│  ┌──────────┐  ┌──────────┐  ┌──────────────────┐  │
│  │ Router   │  │ Fare     │  │ GTFS Importer    │  │
│  │ Engine   │  │ Calculator│  │ (cron or manual) │  │
│  │ (A*)     │  │          │  │                  │  │
│  └──────────┘  └──────────┘  └──────────────────┘  │
└──────────────────────┬──────────────────────────────┘
                       │ SQL
┌──────────────────────▼──────────────────────────────┐
│            PostgreSQL + PostGIS                      │
│  routes | stops | stop_times | fares                 │
└─────────────────────────────────────────────────────┘
```

---

# API Spec

## `GET /api/v1/plan`

Query params:
| Param | Type | Required | Description |
|-------|------|----------|-------------|
| from_lat | float | Y | Origin latitude |
| from_lng | float | Y | Origin longitude |
| to_lat | float | Y | Dest latitude |
| to_lng | float | Y | Dest longitude |
| modes | string | N | Comma-separated filter (default: all) |

Response (GeoJSON):
```json
{
  "routes": [
    {
      "segments": [
        {
          "mode": "tj",
          "route_name": "TJ 6H",
          "from_stop": "Blok M",
          "to_stop": "Pasar Minggu",
          "stops_count": 8,
          "duration_min": 25,
          "fare": 3500,
          "path": { "type": "LineString", "coordinates": [[...]] }
        }
      ],
      "total_fare": 7000,
      "total_duration_min": 45,
      "transfers": 1
    }
  ]
}
```

## `GET /api/v1/stops/nearby`

| Param | Type | Required | Description |
|-------|------|----------|-------------|
| lat | float | Y | Center latitude |
| lng | float | Y | Center longitude |
| radius | int | N | Meters (default: 500) |

## `GET /api/v1/health`

Health check + last GTFS import timestamp.

---

# Route Algorithm

1. Find nearest stops to origin/destination via PostGIS `ST_DWithin`
2. Build graph: stops = nodes, stop_times = edges
3. Run A* heuristic (haversine distance to destination)
4. Score by: transfers count → total duration → fare
5. Return top 3 results sorted by score

---

# GTFS Import Pipeline

1. Fetch GTFS zip from Jakarta Open Data
2. Parse CSV (routes.txt, stops.txt, stop_times.txt)
3. Batch upsert into Postgres with `ON CONFLICT`
4. Trigger fare table update
5. Log import stats

Run: daily cron regardless of update availability. Importer checks data freshness, skips if no change.

---

# Error Handling

| Scenario | HTTP Status | Response |
|----------|-------------|----------|
| Origin no nearby stops | 404 | `{"error": "no_stops_near_origin"}` |
| No route found | 200 | `{"routes": []}` |
| Invalid lat/lng | 400 | `{"error": "invalid_coordinates"}` |
| GTFS import failure | 500 | `{"error": "import_failed"}` |

---

# Frontend Component Tree

```
pages/
├── _app.tsx
├── index.tsx           ← map + search input
├── route/[id].tsx      ← route detail + fare breakdown
components/
├── MapView.tsx          ← Leaflet container
├── SearchBox.tsx        ← autocomplete geocoder
├── RouteCard.tsx        ← route summary card
├── FareBreakdown.tsx    ← per-segment cost
└── LiveMarker.tsx       ← vehicle position (future)
```

---

# Deployment (Phase 1)

| Service | AWS Resource | Spec |
|---------|-------------|------|
| API | ECS Fargate | 0.5 vCPU, 1GB RAM |
| DB | RDS PostgreSQL | db.t4g.micro, 20GB |
| Frontend | S3 + CloudFront | Static export |
| CI/CD | GitHub Actions | lint → test → deploy |

---

# Future Phases

- **Phase 2:** Live KRL/TJ position tracking via reverse-engineered API
- **Phase 3:** Gojek/Grab fare estimate integration
- **Phase 4:** User accounts, saved routes, favorites
- **Phase 5:** Native mobile apps
