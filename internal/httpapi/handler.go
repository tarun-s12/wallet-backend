package httpapi

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"

	"example.com/wallet/internal/wallet"
)

type Handler struct{ service *wallet.Service }

func New(service *wallet.Service) http.Handler {
	h := &Handler{service: service}
	mux := http.NewServeMux()
	mux.HandleFunc("POST /accounts", h.createAccount)
	mux.HandleFunc("GET /accounts/{id}", h.getAccount)
	mux.HandleFunc("POST /accounts/{id}/deposits", h.deposit)
	mux.HandleFunc("POST /transfers", h.transfer)
	return mux
}

func (h *Handler) createAccount(w http.ResponseWriter, r *http.Request) {
	id, err := wallet.NewID()
	if err != nil { writeError(w, err); return }
	a, err := h.service.CreateAccount(r.Context(), id)
	if err != nil { writeError(w, err); return }
	writeJSON(w, http.StatusCreated, a)
}

func (h *Handler) getAccount(w http.ResponseWriter, r *http.Request) {
	a, err := h.service.GetBalance(r.Context(), r.PathValue("id"))
	if err != nil { writeError(w, err); return }
	writeJSON(w, http.StatusOK, a)
}

func (h *Handler) deposit(w http.ResponseWriter, r *http.Request) {
	var req struct { Amount int64 `json:"amount_paise"` }
	if !decode(w, r, &req) { return }
	a, err := h.service.Deposit(r.Context(), r.PathValue("id"), req.Amount, r.Header.Get("Idempotency-Key"))
	if err != nil { writeError(w, err); return }
	writeJSON(w, http.StatusOK, a)
}

func (h *Handler) transfer(w http.ResponseWriter, r *http.Request) {
	var req struct {
		From string `json:"from_account_id"`
		To string `json:"to_account_id"`
		Amount int64 `json:"amount_paise"`
	}
	if !decode(w, r, &req) { return }
	t, err := h.service.Transfer(r.Context(), req.From, req.To, req.Amount, r.Header.Get("Idempotency-Key"))
	if err != nil { writeError(w, err); return }
	writeJSON(w, http.StatusOK, t)
}

func decode(w http.ResponseWriter, r *http.Request, dst any) bool {
	r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()
	if err := dec.Decode(dst); err != nil { writeStatusError(w, http.StatusBadRequest, "invalid JSON request"); return false }
	if err := dec.Decode(&struct{}{}); !errors.Is(err, io.EOF) { writeStatusError(w, http.StatusBadRequest, "request must contain one JSON value"); return false }
	return true
}

func writeError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, wallet.ErrNotFound): writeStatusError(w, http.StatusNotFound, err.Error())
	case errors.Is(err, wallet.ErrInsufficient), errors.Is(err, wallet.ErrInvalidAmount), errors.Is(err, wallet.ErrIdempotencyReuse): writeStatusError(w, http.StatusConflict, err.Error())
	default: writeStatusError(w, http.StatusInternalServerError, "internal server error")
	}
}

func writeStatusError(w http.ResponseWriter, status int, message string) { writeJSON(w, status, map[string]string{"error": message}) }

func writeJSON(w http.ResponseWriter, status int, value any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(value)
}
