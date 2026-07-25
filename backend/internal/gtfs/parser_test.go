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
