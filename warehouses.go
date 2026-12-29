package main

// คลังสินค้า (warehouse): 1 ผู้ใช้มีได้หลายคลัง แต่ละคลังมีสินค้าของตัวเอง
//
// เรื่องสำคัญ: "สิทธิ์" (authorization)
//   login แล้ว (authentication) ไม่ได้แปลว่าแตะข้อมูลของใครก็ได้
//   ทุก request ที่ระบุคลังหรือสินค้า ต้องเช็คก่อนว่าเป็นของคนที่ login อยู่จริง
//   ไม่งั้นแค่เปลี่ยนเลข id ใน URL ก็เห็นของคนอื่นได้ (ช่องโหว่นี้เรียกว่า IDOR)

import (
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

type Warehouse struct {
	ID         int       `json:"id"`
	Name       string    `json:"name"`
	District   string    `json:"district"`   // ชื่อเขต (ไทย)
	DistrictEn string    `json:"districtEn"` // ชื่อเขต (อังกฤษ)
	Address    string    `json:"address"`
	CreatedAt  time.Time `json:"createdAt"`
	// ตัวเลขสรุป (คำนวณตอน query ไม่ได้เก็บในตาราง)
	ItemCount     int `json:"itemCount"`
	TotalQuantity int `json:"totalQuantity"`
	LowStockCount int `json:"lowStockCount"`
}

type warehouseStore struct {
	db    *pgxpool.Pool
	items *itemStore // ใช้ลบไฟล์รูป/โมเดลของสินค้าตอนลบคลัง
}

// ---------- ตัวช่วยเช็คสิทธิ์ (ใช้ร่วมกันหลายไฟล์) ----------

// checkWarehouse เช็คว่าคลังนี้เป็นของผู้ใช้ที่ login อยู่
// ไม่ใช่ของเขา -> ตอบ 404 (ไม่ใช่ 403) คนนอกจะได้ไม่รู้ด้วยซ้ำว่ามีคลัง id นี้อยู่
func checkWarehouse(w http.ResponseWriter, r *http.Request, db *pgxpool.Pool, warehouseID int) bool {
	var ok bool
	err := db.QueryRow(r.Context(),
		`SELECT EXISTS (SELECT 1 FROM warehouses WHERE id = $1 AND owner_id = $2)`,
		warehouseID, userIDFromContext(r.Context()),
	).Scan(&ok)
	if err != nil {
		serverError(w, err)
		return false
	}
	if !ok {
		writeError(w, http.StatusNotFound, "warehouse not found")
	}
	return ok
}

// warehouseFromQuery อ่าน ?warehouseId= แล้วเช็คสิทธิ์
func warehouseFromQuery(w http.ResponseWriter, r *http.Request, db *pgxpool.Pool) (int, bool) {
	id, err := strconv.Atoi(r.URL.Query().Get("warehouseId"))
	if err != nil {
		writeError(w, http.StatusBadRequest, "warehouseId is required")
		return 0, false
	}
	return id, checkWarehouse(w, r, db, id)
}

// ownedItemID อ่าน {id} ของสินค้าจาก URL แล้วเช็คว่าสินค้าอยู่ในคลังของผู้ใช้คนนี้
func ownedItemID(w http.ResponseWriter, r *http.Request, db *pgxpool.Pool) (int, bool) {
	id, ok := pathID(w, r)
	if !ok {
		return 0, false
	}
	var owned bool
	err := db.QueryRow(r.Context(), `
		SELECT EXISTS (
			SELECT 1 FROM items i JOIN warehouses w ON w.id = i.warehouse_id
			WHERE i.id = $1 AND w.owner_id = $2
		)`, id, userIDFromContext(r.Context())).Scan(&owned)
	if err != nil {
		serverError(w, err)
		return 0, false
	}
	if !owned {
		writeError(w, http.StatusNotFound, "item not found")
	}
	return id, owned
}

// ---------- handlers ----------

// list จัดการ GET /api/warehouses -> คลังทั้งหมดของฉัน + ตัวเลขสรุป
func (s *warehouseStore) list(w http.ResponseWriter, r *http.Request) {
	// LEFT JOIN + GROUP BY = นับสินค้าในแต่ละคลัง (คลังที่ยังไม่มีสินค้าก็ยังขึ้น นับเป็น 0)
	// FILTER (WHERE ...) = นับเฉพาะแถวที่เข้าเงื่อนไข
	rows, err := s.db.Query(r.Context(), `
		SELECT w.id, w.name, w.district, w.address, w.created_at,
		       count(i.id),
		       COALESCE(sum(i.quantity), 0),
		       count(i.id) FILTER (WHERE i.quantity <= i.min_stock)
		FROM warehouses w
		LEFT JOIN items i ON i.warehouse_id = w.id
		WHERE w.owner_id = $1
		GROUP BY w.id
		ORDER BY w.id`, userIDFromContext(r.Context()))
	if err != nil {
		serverError(w, err)
		return
	}
	defer rows.Close()

	list := make([]Warehouse, 0)
	for rows.Next() {
		var wh Warehouse
		if err := rows.Scan(&wh.ID, &wh.Name, &wh.District, &wh.Address, &wh.CreatedAt, &wh.ItemCount, &wh.TotalQuantity, &wh.LowStockCount); err != nil {
			serverError(w, err)
			return
		}
		wh.DistrictEn = bangkokDistricts[wh.District]
		list = append(list, wh)
	}
	if err := rows.Err(); err != nil {
		serverError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, list)
}

// warehouseInput body ของ POST และ PATCH (pointer = ไม่ส่งมาก็ได้ สำหรับ PATCH)
type warehouseInput struct {
	Name     *string `json:"name"`
	District *string `json:"district"`
	Address  *string `json:"address"`
}

// validate ตัดช่องว่าง + เช็คค่า คืนข้อความ error (ว่าง = ผ่าน)
func (in *warehouseInput) validate() string {
	for _, p := range []*string{in.Name, in.District, in.Address} {
		if p != nil {
			*p = strings.TrimSpace(*p)
		}
	}
	if in.Name != nil && *in.Name == "" {
		return "name is required"
	}
	if in.District != nil {
		if _, ok := bangkokDistricts[*in.District]; !ok {
			return "unknown district"
		}
	}
	return ""
}

// create จัดการ POST /api/warehouses
func (s *warehouseStore) create(w http.ResponseWriter, r *http.Request) {
	var in warehouseInput
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON")
		return
	}
	if in.Name == nil || in.District == nil {
		writeError(w, http.StatusBadRequest, "name and district are required")
		return
	}
	if msg := in.validate(); msg != "" {
		writeError(w, http.StatusBadRequest, msg)
		return
	}
	address := ""
	if in.Address != nil {
		address = *in.Address
	}

	var wh Warehouse
	err := s.db.QueryRow(r.Context(), `
		INSERT INTO warehouses (owner_id, name, district, address) VALUES ($1, $2, $3, $4)
		RETURNING id, name, district, address, created_at`,
		userIDFromContext(r.Context()), *in.Name, *in.District, address,
	).Scan(&wh.ID, &wh.Name, &wh.District, &wh.Address, &wh.CreatedAt)
	if err != nil {
		serverError(w, err)
		return
	}
	wh.DistrictEn = bangkokDistricts[wh.District]
	writeJSON(w, http.StatusCreated, wh)
}

// update จัดการ PATCH /api/warehouses/{id}
func (s *warehouseStore) update(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	var in warehouseInput
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON")
		return
	}
	if msg := in.validate(); msg != "" {
		writeError(w, http.StatusBadRequest, msg)
		return
	}

	// WHERE owner_id = ... -> แก้ได้เฉพาะคลังของตัวเอง ของคนอื่นจะไม่เจอแถว = 404
	var wh Warehouse
	err := s.db.QueryRow(r.Context(), `
		UPDATE warehouses SET
			name     = COALESCE($3, name),
			district = COALESCE($4, district),
			address  = COALESCE($5, address)
		WHERE id = $1 AND owner_id = $2
		RETURNING id, name, district, address, created_at`,
		id, userIDFromContext(r.Context()), in.Name, in.District, in.Address,
	).Scan(&wh.ID, &wh.Name, &wh.District, &wh.Address, &wh.CreatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		writeError(w, http.StatusNotFound, "warehouse not found")
		return
	}
	if err != nil {
		serverError(w, err)
		return
	}
	wh.DistrictEn = bangkokDistricts[wh.District]
	writeJSON(w, http.StatusOK, wh)
}

// delete จัดการ DELETE /api/warehouses/{id} -> ลบคลัง (สินค้าและประวัติในคลังหายตาม ON DELETE CASCADE)
// กันไว้ว่าต้องเหลืออย่างน้อย 1 คลัง ไม่งั้นหน้าเว็บจะไม่มีที่ให้ใส่สินค้า
func (s *warehouseStore) delete(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	userID := userIDFromContext(r.Context())
	var count int
	if err := s.db.QueryRow(r.Context(), `SELECT count(*) FROM warehouses WHERE owner_id = $1`, userID).Scan(&count); err != nil {
		serverError(w, err)
		return
	}
	if count <= 1 {
		writeError(w, http.StatusConflict, "cannot delete the last warehouse")
		return
	}
	if !checkWarehouse(w, r, s.db, id) {
		return
	}

	// จดชื่อไฟล์รูป/โมเดลของสินค้าในคลังนี้ไว้ก่อน ลบคลังเสร็จค่อยลบไฟล์ตาม
	var files []*string
	rows, err := s.db.Query(r.Context(), `SELECT image_file, model_file FROM items WHERE warehouse_id = $1`, id)
	if err != nil {
		serverError(w, err)
		return
	}
	for rows.Next() {
		var image, model *string
		if err := rows.Scan(&image, &model); err != nil {
			rows.Close()
			serverError(w, err)
			return
		}
		files = append(files, image, model)
	}
	rows.Close()

	if _, err := s.db.Exec(r.Context(), `DELETE FROM warehouses WHERE id = $1 AND owner_id = $2`, id, userID); err != nil {
		serverError(w, err)
		return
	}
	for _, f := range files {
		s.items.removeFile(f)
	}
	w.WriteHeader(http.StatusNoContent)
}
