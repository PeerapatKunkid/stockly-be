package main

import (
	"context"
	"log"
	"net/http"
	"strconv"
	"strings"
	"time"
)

// middleware คือฟังก์ชันที่ห่อ handler อีกชั้น ทำงานก่อน/หลัง handler ตัวจริง
// (คล้าย interceptor ของ axios แต่อยู่ฝั่ง server)

// logRequests พิมพ์ log ทุก request ที่เข้ามา
func logRequests(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		next.ServeHTTP(w, r) // ส่งต่อให้ mux -> handler ตัวจริง
		log.Printf("%s %s (%v)", r.Method, r.URL.Path, time.Since(start))
	})
}

// contextKey ใช้เป็น key ตอนฝากค่าไว้ใน context
// สร้าง type ของตัวเองกันชื่อชนกับ package อื่น
type contextKey string

const userIDKey contextKey = "userID"

// requireAuth ตรวจ access token ก่อนเข้า handler
// ไม่มี token / token ผิด / หมดอายุ -> ตอบ 401 แล้วจบเลย ไม่ไปถึง handler
func (a *authService) requireAuth(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// header ต้องเป็นรูปแบบ "Authorization: Bearer <token>"
		tokenString, found := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
		if !found || tokenString == "" {
			writeError(w, http.StatusUnauthorized, "missing token")
			return
		}

		claims, err := a.parseAccessToken(tokenString)
		if err != nil {
			// FE เห็น 401 แล้วจะไปขอ token ใบใหม่ที่ /api/auth/refresh เอง
			writeError(w, http.StatusUnauthorized, "invalid or expired token")
			return
		}

		userID, err := strconv.Atoi(claims.Subject)
		if err != nil {
			writeError(w, http.StatusUnauthorized, "invalid token subject")
			return
		}

		// ฝาก userID ไว้ใน context ให้ handler ถัดไปดึงไปใช้ได้
		ctx := context.WithValue(r.Context(), userIDKey, userID)
		next.ServeHTTP(w, r.WithContext(ctx))
	})
}

// userIDFromContext ดึง userID ที่ requireAuth ฝากไว้
func userIDFromContext(ctx context.Context) int {
	id, _ := ctx.Value(userIDKey).(int)
	return id
}
