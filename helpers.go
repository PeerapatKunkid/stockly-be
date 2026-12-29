package main

import (
	"encoding/json"
	"net/http"
)

// writeJSON ส่ง response กลับเป็น JSON
// ต้องเขียนตามลำดับ: header -> status code -> body
// (เรียก WriteHeader ไปแล้วจะแก้ header ไม่ได้อีก)
func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(v)
}

// writeError ส่ง error กลับในรูปแบบเดียวกันทุกที่: {"error": "..."}
// FE จะได้อ่าน error ได้แบบเดียวกันหมด
func writeError(w http.ResponseWriter, status int, message string) {
	writeJSON(w, status, map[string]string{"error": message})
}
