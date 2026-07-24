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
	RouteID   string
	StopID    string
	Sequence  int
	Arrival   int // seconds
	Departure int // seconds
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
			continue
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
			Arrival:   int(arr.Seconds()),
			Departure: int(dep.Seconds()),
		})
	}
	return sts, nil
}
