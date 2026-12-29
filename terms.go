package main

// ข้อกำหนดและเงื่อนไขการใช้งาน (Terms & Conditions)
//
//   - เก็บใน users.accepted_terms_version ว่าผู้ใช้ยอมรับเวอร์ชันไหนไปแล้ว (0 = ยังไม่เคย)
//   - แก้เนื้อหาเมื่อไร ให้ขยับ currentTermsVersion -> ทุกคนจะต้องอ่านและกดยอมรับใหม่
//   - หลังบ้านบังคับเองด้วย middleware requireTerms (ไม่ได้พึ่งหน้าบ้านอย่างเดียว)
//     เพราะใครก็ยิง API ตรงๆ ข้ามหน้าเว็บได้ หน้าบ้านกันได้แค่ "หน้าตา" หลังบ้านต้องกัน "ข้อมูล"

import (
	"encoding/json"
	"net/http"
)

const currentTermsVersion = 1

type termsSection struct {
	Title string `json:"title"`
	Body  string `json:"body"`
}

type termsDocument struct {
	Version   int            `json:"version"`
	UpdatedAt string         `json:"updatedAt"`
	Sections  []termsSection `json:"sections"`
}

// เนื้อหาอยู่ที่หลังบ้าน (ไม่ได้ฝังไว้ในหน้าบ้าน) -> เวอร์ชันกับเนื้อหาเปลี่ยนพร้อมกันเสมอ ไม่มีทางไม่ตรงกัน
var terms = termsDocument{
	Version:   currentTermsVersion,
	UpdatedAt: "2026-12-29",
	Sections: []termsSection{
		{
			Title: "1. การยอมรับข้อกำหนด",
			Body:  "เมื่อคุณกด \"ยอมรับ\" ถือว่าคุณได้อ่านและตกลงปฏิบัติตามข้อกำหนดทั้งหมดในเอกสารนี้ หากไม่ยอมรับ คุณจะไม่สามารถใช้งาน Stockly ได้",
		},
		{
			Title: "2. บัญชีผู้ใช้และรหัสผ่าน",
			Body:  "บัญชีผู้ใช้เป็นของคุณเพียงคนเดียว ห้ามให้ผู้อื่นยืมใช้หรือบอกรหัสผ่านกับใคร ทุกรายการที่ทำผ่านบัญชีของคุณจะถูกบันทึกในชื่อของคุณ หากสงสัยว่ารหัสผ่านรั่วไหล ให้แจ้งผู้ดูแลระบบทันที",
		},
		{
			Title: "3. ความถูกต้องของข้อมูลสต็อก",
			Body:  "คุณมีหน้าที่บันทึกการรับเข้าและเบิกออกให้ตรงกับของจริงในคลัง ไม่บันทึกตัวเลขเผื่อหรือย้อนหลังโดยไม่มีเหตุผล หากพบว่าตัวเลขในระบบไม่ตรงกับของจริง ให้ตรวจนับและแจ้งหัวหน้างาน",
		},
		{
			Title: "4. การบันทึกประวัติการใช้งาน",
			Body:  "ระบบจะเก็บประวัติทุกครั้งที่จำนวนสินค้าเปลี่ยน ได้แก่ ผู้ทำรายการ ประเภทรายการ จำนวน ยอดคงเหลือ และเวลา ประวัตินี้ไม่สามารถแก้ไขหรือลบได้ เพื่อใช้ตรวจสอบย้อนหลัง",
		},
		{
			Title: "5. ข้อมูลส่วนบุคคล",
			Body:  "ระบบเก็บเฉพาะข้อมูลที่จำเป็นต่อการทำงาน ได้แก่ ชื่อผู้ใช้ ชื่อที่แสดง และประวัติการทำรายการ รหัสผ่านถูกเก็บแบบเข้ารหัสทางเดียว (hash) ผู้ดูแลระบบเองก็ไม่สามารถอ่านรหัสผ่านของคุณได้",
		},
		{
			Title: "6. การใช้งานที่ไม่อนุญาต",
			Body:  "ห้ามพยายามเข้าถึงระบบโดยไม่ได้รับอนุญาต ห้ามรบกวนการทำงานของระบบ และห้ามนำข้อมูลสินค้าหรือข้อมูลภายในออกไปเปิดเผยภายนอกองค์กร การฝ่าฝืนอาจถูกระงับบัญชีทันที",
		},
		{
			Title: "7. การเปลี่ยนแปลงข้อกำหนด",
			Body:  "ข้อกำหนดนี้อาจมีการปรับปรุงเป็นครั้งคราว ทุกครั้งที่มีเวอร์ชันใหม่ ระบบจะให้คุณอ่านและกดยอมรับอีกครั้งก่อนใช้งานต่อ",
		},
	},
}

// getTerms จัดการ GET /api/terms -> ส่งเนื้อหาข้อกำหนดเวอร์ชันปัจจุบัน
func (a *authService) getTerms(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, terms)
}

// acceptTerms จัดการ POST /api/auth/accept-terms -> บันทึกว่าผู้ใช้คนนี้ยอมรับแล้ว
func (a *authService) acceptTerms(w http.ResponseWriter, r *http.Request) {
	// ให้หน้าบ้านส่งเวอร์ชันที่ผู้ใช้ "เห็น" มาด้วย
	// กันกรณีเปิดหน้าค้างไว้ แล้วระหว่างนั้นมีเวอร์ชันใหม่ออกมา -> ต้องอ่านฉบับใหม่ก่อน
	var input struct {
		Version int `json:"version"`
	}
	if err := json.NewDecoder(r.Body).Decode(&input); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON")
		return
	}
	if input.Version != currentTermsVersion {
		writeError(w, http.StatusConflict, "terms version outdated")
		return
	}

	userID := userIDFromContext(r.Context())
	if _, err := a.db.Exec(r.Context(), `
		UPDATE users SET accepted_terms_version = $1, terms_accepted_at = now()
		WHERE id = $2`,
		currentTermsVersion, userID); err != nil {
		serverError(w, err)
		return
	}

	user, err := a.findUserByID(r, userID)
	if err != nil {
		serverError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, user) // คืน user ที่ termsAccepted = true แล้ว
}

// requireTerms middleware: ยังไม่ยอมรับข้อกำหนดเวอร์ชันล่าสุด -> 403 ห้ามใช้ API ข้อมูลคลัง
// ต้องวางต่อจาก requireAuth (ต้องรู้ก่อนว่าเป็นใคร)
//
// ข้อแลกเปลี่ยน: ต้อง query database เพิ่ม 1 ครั้งทุก request
// (ทางเลือกคือฝังเวอร์ชันไว้ใน JWT แต่หลังกดยอมรับต้องออก token ใหม่ ซับซ้อนกว่า)
func (a *authService) requireTerms(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var accepted int
		err := a.db.QueryRow(r.Context(),
			`SELECT accepted_terms_version FROM users WHERE id = $1`,
			userIDFromContext(r.Context()),
		).Scan(&accepted)
		if err != nil {
			writeError(w, http.StatusUnauthorized, "user not found")
			return
		}
		// 403 Forbidden = รู้ว่าเป็นใคร แต่ยังไม่มีสิทธิ์ (ต่างจาก 401 ที่ยังไม่รู้ว่าเป็นใคร)
		if accepted < currentTermsVersion {
			writeError(w, http.StatusForbidden, "terms not accepted")
			return
		}
		next.ServeHTTP(w, r)
	})
}
