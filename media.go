package main

// รูปสินค้า (2D) และโมเดล 3D (.glb)
//
// การอัปโหลดไฟล์ใช้ multipart/form-data (แบบเดียวกับ <form enctype="multipart/form-data">)
// ไม่ใช่ JSON เพราะ JSON ส่งไฟล์ binary ตรงๆ ไม่ได้
//
// ที่เก็บ:
//   - ตัวไฟล์   -> โฟลเดอร์ uploads/items/ บนดิสก์
//   - ชื่อไฟล์  -> คอลัมน์ image_file / model_file ในตาราง items
//
// ระบบจริงมักเก็บไฟล์ใน object storage เช่น S3 / Cloudflare R2 แทนดิสก์ของ server
// (server หลายเครื่องใช้ร่วมกันได้ และไม่หายตอน deploy ใหม่) แต่หลักการเหมือนกัน

import (
	"bytes"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/jackc/pgx/v5"
)

const (
	maxImageSize = 5 << 20  // 5 MB (<< 20 = คูณ 1024*1024)
	maxModelSize = 25 << 20 // 25 MB
	uploadsURL   = "/uploads/items/"
)

// รูปทรงที่หน้าบ้านสร้าง 3D ให้ได้ (ต้องตรงกับ CHECK ใน schema.sql)
var validShapes = map[string]bool{"box": true, "roll": true, "sheet": true, "bottle": true, "can": true, "bag": true}

// ชนิดรูปที่ยอมรับ -> นามสกุลไฟล์
var imageTypes = map[string]string{"image/png": ".png", "image/jpeg": ".jpg", "image/webp": ".webp"}

// fileURL แปลงชื่อไฟล์เป็น URL (nil = ไม่มีไฟล์)
func fileURL(file *string) *string {
	if file == nil {
		return nil
	}
	url := uploadsURL + *file
	return &url
}

// itemsDir โฟลเดอร์ที่เก็บไฟล์ของสินค้า
func (s *itemStore) itemsDir() string {
	return filepath.Join(s.uploadDir, "items")
}

// removeFile ลบไฟล์เก่าทิ้ง (ไม่เจอก็ไม่เป็นไร แค่ log ไว้)
func (s *itemStore) removeFile(file *string) {
	if file == nil {
		return
	}
	// filepath.Base กันชื่อไฟล์แปลกๆ เช่น "../../main.go" ไม่ให้หลุดออกนอกโฟลเดอร์
	if err := os.Remove(filepath.Join(s.itemsDir(), filepath.Base(*file))); err != nil && !errors.Is(err, os.ErrNotExist) {
		log.Printf("WARN: remove file: %v", err)
	}
}

// readUpload อ่านไฟล์จาก field "file" ของ multipart form โดยจำกัดขนาด
func readUpload(w http.ResponseWriter, r *http.Request, maxSize int64) ([]byte, bool) {
	// MaxBytesReader = อ่านเกินกำหนดแล้วหยุด กันคนส่งไฟล์ใหญ่มากๆ มาให้ server เต็ม
	r.Body = http.MaxBytesReader(w, r.Body, maxSize+1024*1024) // เผื่อส่วนหัวของ form
	file, _, err := r.FormFile("file")
	if err != nil {
		var tooBig *http.MaxBytesError
		if errors.As(err, &tooBig) {
			writeError(w, http.StatusRequestEntityTooLarge, "file is too large")
		} else {
			writeError(w, http.StatusBadRequest, "file is required")
		}
		return nil, false
	}
	defer file.Close()

	data, err := io.ReadAll(io.LimitReader(file, maxSize+1))
	if err != nil {
		writeError(w, http.StatusBadRequest, "cannot read file")
		return nil, false
	}
	if int64(len(data)) > maxSize {
		writeError(w, http.StatusRequestEntityTooLarge, "file is too large")
		return nil, false
	}
	return data, true
}

// saveFile เขียนไฟล์ลงดิสก์ด้วยชื่อสุ่ม แล้วคืนชื่อไฟล์
// ชื่อสุ่มทุกครั้ง = URL ใหม่ทุกครั้ง browser จะไม่โชว์รูปเก่าจาก cache
// (และไม่ใช้ชื่อไฟล์ที่ผู้ใช้ส่งมา เพราะอาจมีอักขระอันตรายหรือชื่อซ้ำกัน)
func (s *itemStore) saveFile(itemID int, ext string, data []byte) (string, error) {
	if err := os.MkdirAll(s.itemsDir(), 0o755); err != nil {
		return "", err
	}
	b := make([]byte, 8)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	name := fmt.Sprintf("%d-%s%s", itemID, hex.EncodeToString(b), ext)
	return name, os.WriteFile(filepath.Join(s.itemsDir(), name), data, 0o644)
}

// setFile บันทึกชื่อไฟล์ใหม่ลงคอลัมน์ (image_file หรือ model_file) แล้วลบไฟล์เก่าทิ้ง
// column มาจากโค้ดเราเท่านั้น (ไม่ใช่จากผู้ใช้) เลยต่อ string ได้อย่างปลอดภัย
func (s *itemStore) setFile(w http.ResponseWriter, r *http.Request, id int, column string, newFile *string) {
	var oldFile *string
	// WITH old = อ่านค่าเดิมเก็บไว้ก่อน (FOR UPDATE = ล็อกแถวไว้ คนอื่นแก้แทรกไม่ได้)
	// แล้ว UPDATE เป็นค่าใหม่ และคืนค่าเดิมออกมา เพื่อเอาไปลบไฟล์เก่า ทั้งหมดนี้อยู่ในคำสั่งเดียว
	err := s.db.QueryRow(r.Context(),
		`WITH old AS (SELECT `+column+` AS file FROM items WHERE id = $1 FOR UPDATE)
		 UPDATE items SET `+column+` = $2 FROM old WHERE items.id = $1
		 RETURNING old.file`,
		id, newFile,
	).Scan(&oldFile)
	if errors.Is(err, pgx.ErrNoRows) {
		s.removeFile(newFile) // ไม่มีสินค้านี้ ลบไฟล์ที่เพิ่งเขียนทิ้ง
		writeError(w, http.StatusNotFound, "item not found")
		return
	}
	if err != nil {
		s.removeFile(newFile)
		serverError(w, err)
		return
	}
	s.removeFile(oldFile)

	item, err := scanItem(s.db.QueryRow(r.Context(), `SELECT `+itemColumns+` FROM items WHERE id = $1`, id))
	if err != nil {
		serverError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, item)
}

// pathID อ่าน {id} จาก URL
func pathID(w http.ResponseWriter, r *http.Request) (int, bool) {
	id, err := strconv.Atoi(r.PathValue("id"))
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid id")
		return 0, false
	}
	return id, true
}

// uploadImage จัดการ POST /api/items/{id}/image (multipart, field "file")
func (s *itemStore) uploadImage(w http.ResponseWriter, r *http.Request) {
	id, ok := ownedItemID(w, r, s.db) // ต้องเป็นสินค้าในคลังของเราเท่านั้น
	if !ok {
		return
	}
	data, ok := readUpload(w, r, maxImageSize)
	if !ok {
		return
	}
	// ดูชนิดไฟล์จาก "เนื้อไฟล์จริง" (ไบต์แรกๆ) ไม่เชื่อนามสกุลหรือ Content-Type ที่ผู้ใช้ส่งมา
	// เพราะใครก็เปลี่ยนชื่อ virus.exe เป็น cat.png ได้
	ext, ok := imageTypes[http.DetectContentType(data)]
	if !ok {
		writeError(w, http.StatusBadRequest, "image must be PNG, JPEG or WebP")
		return
	}
	name, err := s.saveFile(id, ext, data)
	if err != nil {
		serverError(w, err)
		return
	}
	s.setFile(w, r, id, "image_file", &name)
}

// uploadModel จัดการ POST /api/items/{id}/model (ไฟล์ .glb)
func (s *itemStore) uploadModel(w http.ResponseWriter, r *http.Request) {
	id, ok := ownedItemID(w, r, s.db) // ต้องเป็นสินค้าในคลังของเราเท่านั้น
	if !ok {
		return
	}
	data, ok := readUpload(w, r, maxModelSize)
	if !ok {
		return
	}
	// ไฟล์ .glb ทุกไฟล์ขึ้นต้นด้วย 4 ไบต์ "glTF" (เรียกว่า magic number)
	if !bytes.HasPrefix(data, []byte("glTF")) {
		writeError(w, http.StatusBadRequest, "model must be a .glb file")
		return
	}
	name, err := s.saveFile(id, ".glb", data)
	if err != nil {
		serverError(w, err)
		return
	}
	s.setFile(w, r, id, "model_file", &name)
}

// deleteImage / deleteModel จัดการ DELETE /api/items/{id}/image และ /model
func (s *itemStore) deleteImage(w http.ResponseWriter, r *http.Request) {
	if id, ok := ownedItemID(w, r, s.db); ok {
		s.setFile(w, r, id, "image_file", nil)
	}
}

func (s *itemStore) deleteModel(w http.ResponseWriter, r *http.Request) {
	if id, ok := ownedItemID(w, r, s.db); ok {
		s.setFile(w, r, id, "model_file", nil)
	}
}

// serveUploads เสิร์ฟไฟล์ใน uploads/ ที่ GET /uploads/...
//
// ทำไมเส้นนี้ไม่ต้อง login?
// <img src> กับตัวโหลดโมเดล 3D ส่ง header Authorization เองไม่ได้ ถ้าบังคับ token รูปจะไม่ขึ้น
// ชื่อไฟล์สุ่มยาว เดาไม่ได้ ถือว่าพอสำหรับรูปสินค้า (ถ้าเป็นไฟล์ลับจริงๆ ต้องใช้ signed URL)
func serveUploads(dir string) http.Handler {
	files := http.StripPrefix("/uploads/", http.FileServer(http.Dir(dir)))
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// ไม่ให้เปิดดูรายชื่อไฟล์ทั้งโฟลเดอร์ (path ที่ลงท้ายด้วย / = ขอดูโฟลเดอร์)
		if strings.HasSuffix(r.URL.Path, "/") {
			http.NotFound(w, r)
			return
		}
		// บอก browser ว่าอย่าเดาชนิดไฟล์เอง (กันไฟล์ที่แอบเป็น HTML/JS ถูกรันเป็นหน้าเว็บ)
		w.Header().Set("X-Content-Type-Options", "nosniff")
		// ชื่อไฟล์ไม่ซ้ำเดิมอยู่แล้ว ให้ browser cache ไว้ได้นาน
		w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
		files.ServeHTTP(w, r)
	})
}
