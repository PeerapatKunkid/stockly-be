package main

// ระบบ login แบบ 2 token
//
//  1. Access token (JWT)  อายุสั้น 15 นาที
//     - ส่งกลับใน JSON, FE เก็บไว้ใน memory แล้วแนบมากับทุก request: Authorization: Bearer <token>
//     - server ตรวจได้เลยด้วย secret โดยไม่ต้องค้นใน database (เพราะ JWT มีลายเซ็นในตัว)
//
//  2. Refresh token  อายุยาว 7 วัน
//     - เป็น string สุ่ม เก็บใน httpOnly cookie (JS ฝั่ง browser อ่านไม่ได้ -> ปลอดภัยจาก XSS)
//     - ใช้ขอ access token ใบใหม่ตอนใบเก่าหมดอายุ หรือตอนกด refresh หน้าเว็บ
//     - server จดไว้ในตาราง refresh_tokens -> logout แล้วลบทิ้งได้ทันที

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"time"

	"github.com/golang-jwt/jwt/v5"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"golang.org/x/crypto/bcrypt"
)

const (
	// ลองเปลี่ยนเป็น 30 * time.Second เพื่อดู refresh token ทำงานจริงใน Network tab
	accessTokenTTL  = 15 * time.Minute
	refreshTokenTTL = 7 * 24 * time.Hour

	refreshCookieName = "refresh_token"
)

// User คือผู้ใช้ในระบบ (แถวในตาราง users)
type User struct {
	ID       int    `json:"id"`
	Username string `json:"username"`
	Name     string `json:"name"`
	// ยอมรับข้อกำหนดเวอร์ชันล่าสุดแล้วหรือยัง (หน้าบ้านใช้ตัดสินว่าจะพาไปหน้า terms ไหม)
	TermsAccepted bool `json:"termsAccepted"`
}

// userColumns คอลัมน์ของ User ที่ SELECT ทุกครั้ง (เรียงตรงกับ Scan)
// คำนวณ termsAccepted ใน SQL เลย: เวอร์ชันที่ยอมรับ >= เวอร์ชันปัจจุบัน -> true
var userColumns = `id, username, name, accepted_terms_version >= ` + strconv.Itoa(currentTermsVersion)

// accessClaims คือข้อมูลที่ฝังอยู่ใน JWT
// RegisteredClaims มี field มาตรฐาน เช่น sub (เจ้าของ token), exp (หมดอายุ), iat (ออกเมื่อ)
// ข้อควรรู้: ใครก็ถอด JWT อ่านได้ (แค่ base64) อย่าใส่ข้อมูลลับ ลายเซ็นมีไว้กันแก้ไข ไม่ได้กันอ่าน
type accessClaims struct {
	Username string `json:"username"`
	jwt.RegisteredClaims
}

// authService รวมทุกอย่างเกี่ยวกับ login ไว้ที่เดียว
type authService struct {
	db        *pgxpool.Pool
	jwtSecret []byte
}

// ---------- สร้าง / ตรวจ token ----------

// createAccessToken สร้าง JWT ที่เซ็นด้วย secret ของ server
func (a *authService) createAccessToken(user User) (string, error) {
	now := time.Now()
	claims := accessClaims{
		Username: user.Username,
		RegisteredClaims: jwt.RegisteredClaims{
			Subject:   strconv.Itoa(user.ID),
			IssuedAt:  jwt.NewNumericDate(now),
			ExpiresAt: jwt.NewNumericDate(now.Add(accessTokenTTL)),
		},
	}
	// HS256 = เซ็นด้วย secret ตัวเดียว (ใช้ทั้งเซ็นและตรวจ)
	return jwt.NewWithClaims(jwt.SigningMethodHS256, claims).SignedString(a.jwtSecret)
}

// parseAccessToken ตรวจลายเซ็น + วันหมดอายุ แล้วคืน claims ข้างใน
func (a *authService) parseAccessToken(tokenString string) (*accessClaims, error) {
	claims := &accessClaims{}
	_, err := jwt.ParseWithClaims(tokenString, claims, func(t *jwt.Token) (any, error) {
		return a.jwtSecret, nil
	}, jwt.WithValidMethods([]string{"HS256"})) // ยอมรับเฉพาะ HS256 กันการปลอม algorithm
	if err != nil {
		return nil, err
	}
	return claims, nil
}

// hashToken แปลง refresh token เป็น hash ก่อนเก็บลง database
// ถ้า database หลุดออกไป คนร้ายได้แค่ hash เอาไปใช้แทน token จริงไม่ได้
// (ใช้ sha256 ได้ เพราะ token สุ่มยาวมากอยู่แล้ว เดาไม่ได้ ต่างจากรหัสผ่านที่ต้องใช้ bcrypt)
func hashToken(token string) string {
	sum := sha256.Sum256([]byte(token))
	return hex.EncodeToString(sum[:])
}

// newRefreshToken สุ่ม string ยาว 64 ตัว (เดาไม่ได้) แล้วจด hash ไว้ในตาราง refresh_tokens
func (a *authService) newRefreshToken(r *http.Request, userID int) (string, error) {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	token := hex.EncodeToString(b)

	_, err := a.db.Exec(r.Context(),
		`INSERT INTO refresh_tokens (token_hash, user_id, expires_at) VALUES ($1, $2, $3)`,
		hashToken(token), userID, time.Now().Add(refreshTokenTTL))
	return token, err
}

// setRefreshCookie ใส่ refresh token ลง cookie
func setRefreshCookie(w http.ResponseWriter, token string, maxAge int) {
	http.SetCookie(w, &http.Cookie{
		Name:     refreshCookieName,
		Value:    token,
		Path:     "/api/auth", // browser จะส่ง cookie นี้มาเฉพาะ /api/auth/* เท่านั้น
		MaxAge:   maxAge,      // วินาที, ค่าติดลบ = ลบ cookie
		HttpOnly: true,        // JS อ่านไม่ได้ (document.cookie มองไม่เห็น)
		SameSite: http.SameSiteStrictMode,
		Secure:   false, // dev ใช้ http ได้, ขึ้น production (https) ต้องเป็น true
	})
}

// issueTokens ออก token ทั้ง 2 ใบ: refresh ลง cookie, access ส่งกลับใน JSON
func (a *authService) issueTokens(w http.ResponseWriter, r *http.Request, user User) {
	accessToken, err := a.createAccessToken(user)
	if err != nil {
		serverError(w, err)
		return
	}
	refreshToken, err := a.newRefreshToken(r, user.ID)
	if err != nil {
		serverError(w, err)
		return
	}

	setRefreshCookie(w, refreshToken, int(refreshTokenTTL.Seconds()))
	writeJSON(w, http.StatusOK, map[string]any{
		"accessToken": accessToken,
		"user":        user,
	})
}

// findUserByID ดึงผู้ใช้จาก id, ไม่เจอ = คืน pgx.ErrNoRows
func (a *authService) findUserByID(r *http.Request, id int) (User, error) {
	var u User
	err := a.db.QueryRow(r.Context(),
		`SELECT `+userColumns+` FROM users WHERE id = $1`, id,
	).Scan(&u.ID, &u.Username, &u.Name, &u.TermsAccepted)
	return u, err
}

// ---------- handlers ----------

// login จัดการ POST /api/auth/login
func (a *authService) login(w http.ResponseWriter, r *http.Request) {
	var input struct {
		Username string `json:"username"`
		Password string `json:"password"`
	}
	if err := json.NewDecoder(r.Body).Decode(&input); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON")
		return
	}

	var user User
	var passwordHash string
	err := a.db.QueryRow(r.Context(),
		`SELECT `+userColumns+`, password_hash FROM users WHERE username = $1`, input.Username,
	).Scan(&user.ID, &user.Username, &user.Name, &user.TermsAccepted, &passwordHash)

	// ErrNoRows = ไม่มี username นี้ (ไม่ใช่ database พัง)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		serverError(w, err)
		return
	}

	// เทียบรหัสผ่านกับ hash (bcrypt hash รหัสที่พิมพ์มาแล้วเทียบให้)
	// ตอบ error เดียวกันทั้งกรณีไม่มี user และรหัสผิด -> คนนอกเดาไม่ได้ว่ามี username นี้ไหม
	if err != nil || bcrypt.CompareHashAndPassword([]byte(passwordHash), []byte(input.Password)) != nil {
		writeError(w, http.StatusUnauthorized, "invalid username or password")
		return
	}

	a.issueTokens(w, r, user)
}

// refresh จัดการ POST /api/auth/refresh -> ใช้ refresh token (ใน cookie) แลก access token ใบใหม่
func (a *authService) refresh(w http.ResponseWriter, r *http.Request) {
	cookie, err := r.Cookie(refreshCookieName)
	if err != nil {
		writeError(w, http.StatusUnauthorized, "no refresh token")
		return
	}

	// rotation: ลบ token ใบเดิมทิ้งทันทีที่ใช้ แล้วออกใบใหม่ให้
	// ถ้า refresh token หลุดไป คนร้ายใช้ได้แค่ครั้งเดียว
	// DELETE ... RETURNING ทำในคำสั่งเดียว: 2 request ที่ใช้ token เดียวกันพร้อมกัน จะมีแค่ใบเดียวที่สำเร็จ
	var userID int
	var expiresAt time.Time
	err = a.db.QueryRow(r.Context(),
		`DELETE FROM refresh_tokens WHERE token_hash = $1 RETURNING user_id, expires_at`,
		hashToken(cookie.Value),
	).Scan(&userID, &expiresAt)

	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		serverError(w, err)
		return
	}
	if err != nil || time.Now().After(expiresAt) {
		setRefreshCookie(w, "", -1)
		writeError(w, http.StatusUnauthorized, "refresh token expired")
		return
	}

	user, err := a.findUserByID(r, userID)
	if err != nil {
		writeError(w, http.StatusUnauthorized, "user not found")
		return
	}
	a.issueTokens(w, r, user)
}

// logout จัดการ POST /api/auth/logout -> ลบ refresh token ทั้งใน database และ cookie
// (access token ที่ออกไปแล้วยังใช้ได้จนหมดอายุ เพราะ JWT ยกเลิกไม่ได้ นี่คือเหตุผลที่ต้องให้อายุสั้น)
func (a *authService) logout(w http.ResponseWriter, r *http.Request) {
	if cookie, err := r.Cookie(refreshCookieName); err == nil {
		if _, err := a.db.Exec(r.Context(),
			`DELETE FROM refresh_tokens WHERE token_hash = $1`, hashToken(cookie.Value)); err != nil {
			serverError(w, err)
			return
		}
	}
	setRefreshCookie(w, "", -1)
	w.WriteHeader(http.StatusNoContent)
}

// me จัดการ GET /api/auth/me -> คืนข้อมูลผู้ใช้ที่ login อยู่ (ต้องผ่าน requireAuth ก่อน)
func (a *authService) me(w http.ResponseWriter, r *http.Request) {
	user, err := a.findUserByID(r, userIDFromContext(r.Context()))
	if err != nil {
		writeError(w, http.StatusUnauthorized, "user not found")
		return
	}
	writeJSON(w, http.StatusOK, user)
}
