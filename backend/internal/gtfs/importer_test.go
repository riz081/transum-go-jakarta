package gtfs

import (
	"archive/zip"
	"bytes"
	"database/sql"
	"os"
	"testing"

	_ "github.com/lib/pq"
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
