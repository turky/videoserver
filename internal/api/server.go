// Package api is the JSON HTTP API used by the web UI.
package api

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"time"

	"videoserver/internal/config"
	"videoserver/internal/db"
	"videoserver/internal/encoder"
	"videoserver/internal/epg"
	"videoserver/internal/recorder"
	"videoserver/internal/tuner"
)

type Server struct {
	DB     *db.DB
	Rec    *recorder.Service
	Tuners *tuner.Manager
	EPG    *epg.Daily
	Enc    *encoder.Service
	Log    *slog.Logger
	// Static serves the web UI at "/" (nil: a short notice).
	Static http.Handler
	// BasePath mounts everything under this path (e.g. "/videoserver";
	// "" = "/"), for a reverse proxy that forwards the path unchanged.
	BasePath string
	// Links are shown at the right end of the menu.
	Links []config.Link
	Now   func() time.Time
}

func (s *Server) now() time.Time {
	if s.Now != nil {
		return s.Now()
	}
	return time.Now()
}

func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/channels", s.listChannels)
	mux.HandleFunc("PATCH /api/channels/{id}", s.patchChannel)
	mux.HandleFunc("PUT /api/channels/order", s.putChannelOrder)
	mux.HandleFunc("GET /api/programs", s.listPrograms)
	mux.HandleFunc("GET /api/search", s.searchPrograms)
	mux.HandleFunc("GET /api/programs/{nid}/{sid}/{eid}", s.getProgram)
	mux.HandleFunc("GET /api/reservations", s.listReservations)
	mux.HandleFunc("POST /api/reservations", s.createReservation)
	mux.HandleFunc("DELETE /api/reservations/{id}", s.cancelReservation)
	mux.HandleFunc("GET /api/rules", s.listRules)
	mux.HandleFunc("POST /api/rules", s.createRule)
	mux.HandleFunc("PUT /api/rules/{id}", s.updateRule)
	mux.HandleFunc("DELETE /api/rules/{id}", s.deleteRule)
	mux.HandleFunc("GET /api/recordings", s.listRecordings)
	mux.HandleFunc("GET /api/recordings/{id}/file", s.recordingFile)
	mux.HandleFunc("GET /api/recordings/{id}/mp4", s.recordingMP4)
	mux.HandleFunc("DELETE /api/recordings/{id}", s.deleteRecording)
	mux.HandleFunc("POST /api/recordings/{id}/encode", s.startEncode)
	mux.HandleFunc("DELETE /api/recordings/{id}/encode", s.cancelEncode)
	mux.HandleFunc("GET /api/tuners", s.tuners)
	mux.HandleFunc("GET /api/epg", s.epgStatus)
	mux.HandleFunc("POST /api/epg/update", s.epgUpdate)
	mux.HandleFunc("GET /api/system", s.system)
	mux.HandleFunc("GET /api/ui", s.ui)
	mux.HandleFunc("/api/", func(w http.ResponseWriter, r *http.Request) {
		writeError(w, http.StatusNotFound, "not found")
	})
	if s.Static != nil {
		mux.Handle("/", s.Static)
	} else {
		mux.HandleFunc("GET /{$}", func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "text/plain; charset=utf-8")
			w.Write([]byte("videoserver API is running. Web UI is not built yet.\n"))
		})
	}
	return s.logRequests(s.mount(mux))
}

// mount serves h under BasePath. "/" and BasePath without the trailing slash
// redirect to BasePath + "/" (the UI uses relative URLs, so it needs the slash).
func (s *Server) mount(h http.Handler) http.Handler {
	base := strings.TrimSuffix(s.BasePath, "/")
	if base == "" {
		return h
	}
	root := http.NewServeMux()
	root.Handle(base+"/", http.StripPrefix(base, h))
	redirect := func(w http.ResponseWriter, r *http.Request) {
		u := base + "/"
		if r.URL.RawQuery != "" {
			u += "?" + r.URL.RawQuery
		}
		http.Redirect(w, r, u, http.StatusMovedPermanently)
	}
	root.HandleFunc("GET "+base, redirect)
	root.HandleFunc("GET /{$}", redirect)
	return root
}

func (s *Server) logRequests(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		sw := &statusWriter{ResponseWriter: w, status: http.StatusOK}
		next.ServeHTTP(sw, r)
		level := slog.LevelDebug
		if r.Method != http.MethodGet || sw.status >= 500 {
			level = slog.LevelInfo
		}
		s.Log.Log(r.Context(), level, "http", "method", r.Method, "path", r.URL.Path,
			"status", sw.status, "elapsed", time.Since(start).Round(time.Millisecond))
	})
}

type statusWriter struct {
	http.ResponseWriter
	status int
}

func (w *statusWriter) WriteHeader(code int) {
	w.status = code
	w.ResponseWriter.WriteHeader(code)
}

// Unwrap lets http.ResponseController reach the underlying writer.
func (w *statusWriter) Unwrap() http.ResponseWriter { return w.ResponseWriter }

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	// 番組表や状態は時刻とともに変わるので、ブラウザに保存させない
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	enc := json.NewEncoder(w)
	enc.SetEscapeHTML(false)
	enc.Encode(v)
}

func writeError(w http.ResponseWriter, status int, msg string) {
	writeJSON(w, status, map[string]string{"error": msg})
}

// internalError logs err and answers 500 (or nothing if the client left).
func (s *Server) internalError(w http.ResponseWriter, r *http.Request, err error) {
	if errors.Is(err, context.Canceled) {
		return
	}
	if errors.Is(err, sql.ErrNoRows) {
		writeError(w, http.StatusNotFound, "not found")
		return
	}
	s.Log.Error("http handler", "path", r.URL.Path, "err", err)
	writeError(w, http.StatusInternalServerError, "internal error")
}

func decodeJSON(w http.ResponseWriter, r *http.Request, v any) bool {
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<16))
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON: "+err.Error())
		return false
	}
	return true
}

func pathInt(w http.ResponseWriter, r *http.Request, name string) (int64, bool) {
	v, err := strconv.ParseInt(r.PathValue(name), 10, 64)
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid "+name)
		return 0, false
	}
	return v, true
}

// parseTime accepts RFC 3339 or unix seconds.
func parseTime(s string) (time.Time, error) {
	if n, err := strconv.ParseInt(s, 10, 64); err == nil {
		return time.Unix(n, 0), nil
	}
	return time.Parse(time.RFC3339, s)
}
