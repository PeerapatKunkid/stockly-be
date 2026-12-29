package main

// รับเข้า / เบิกออก / โอนย้ายระหว่างคลัง + ประวัติการเคลื่อนไหวของสต็อก
//
// หลักการ: จำนวนสินค้าเปลี่ยนได้ทางเดียวคือ "ทำรายการ" ทุกครั้งที่ยอดเปลี่ยนจะมีบันทึก 1 แถวในตาราง stock_movements
// ย้อนดูได้เสมอว่า ใคร ทำอะไร กี่ชิ้น เมื่อไร และเหลือเท่าไร (แบบเดียวกับ statement บัญชีธนาคาร)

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

// Movement คือรายการเคลื่อนไหว 1 ครั้ง
type Movement struct {
	ID               int       `json:"id"`
	WarehouseID      int       `json:"warehouseId"`
	ItemID           *int      `json:"itemId"` // pointer เพราะเป็น NULL ได้ (สินค้าถูกลบไปแล้ว) -> JSON เป็น null
	ItemName         string    `json:"itemName"`
	Type             string    `json:"type"` // "initial" | "in" | "out" | "transfer_in" | "transfer_out"
	Quantity         int       `json:"quantity"`
	BalanceAfter     int       `json:"balanceAfter"`
	Note             string    `json:"note"`
	UserName         *string   `json:"userName"`         // NULL ได้ถ้าผู้ใช้ถูกลบ
	RefWarehouseName *string   `json:"refWarehouseName"` // โอนย้าย: คลังปลายทาง/ต้นทาง
	CreatedAt        time.Time `json:"createdAt"`        // แปลงเป็น JSON ให้เองเป็นรูปแบบ ISO เช่น "2026-12-29T10:00:00Z"
}

const maxNoteLength = 200

var movementTypes = map[string]bool{"initial": true, "in": true, "out": true, "transfer_in": true, "transfer_out": true}

// insertMovement บันทึกประวัติ 1 แถว ต้องเรียกภายใน transaction เดียวกับที่เปลี่ยนจำนวนสินค้า
// รับ pgx.Tx (ไม่ใช่ pool) เพื่อบังคับว่าต้องอยู่ใน transaction
// refWarehouseID = คลังอีกฝั่งของการโอนย้าย (nil = ไม่ใช่การโอน)
func insertMovement(r *http.Request, tx pgx.Tx, item Item, movementType string, quantity int, note string, refWarehouseID *int) error {
	_, err := tx.Exec(r.Context(), `
		INSERT INTO stock_movements (warehouse_id, item_id, item_name, user_id, type, quantity, balance_after, note, ref_warehouse_id)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9)`,
		item.WarehouseID, item.ID, item.Name, userIDFromContext(r.Context()), movementType, quantity, item.Quantity, note, refWarehouseID)
	return err
}

// readNote ตัดช่องว่าง + เช็คความยาว (นับเป็นตัวอักษร ไม่ใช่ byte เพราะภาษาไทย 1 ตัวใช้ 3 byte)
func readNote(w http.ResponseWriter, note string) (string, bool) {
	note = strings.TrimSpace(note)
	if len([]rune(note)) > maxNoteLength {
		writeError(w, http.StatusBadRequest, "note is too long")
		return "", false
	}
	return note, true
}

// takeStock ลดจำนวนสินค้าแบบปลอดภัย: ลดได้เฉพาะตอนที่ลดแล้วไม่ติดลบ
//
// ทำไมไม่ SELECT จำนวนก่อน แล้วค่อย UPDATE?
//
//	ถ้า 2 คนเบิกพร้อมกัน ทั้งคู่อาจ SELECT เห็นว่าเหลือ 5 แล้วเบิก 5 เหมือนกัน -> ยอดติดลบ (race condition)
//	ให้ database เช็คและแก้ในคำสั่งเดียว: database ล็อกแถวนี้ระหว่าง UPDATE คนที่ 2 ต้องรอ
//	แล้วจะเห็นยอดใหม่ที่เหลือ 0 -> เงื่อนไขไม่ผ่าน
func takeStock(w http.ResponseWriter, r *http.Request, tx pgx.Tx, itemID, delta int) (Item, bool) {
	item, err := scanItem(tx.QueryRow(r.Context(), `
		UPDATE items SET quantity = quantity + $2
		WHERE id = $1 AND quantity + $2 >= 0
		RETURNING `+itemColumns,
		itemID, delta,
	))
	if errors.Is(err, pgx.ErrNoRows) {
		// ไม่มีแถวไหนถูกแก้ = ของไม่พอ (เช็คแล้วว่าสินค้ามีอยู่จริงตอน ownedItemID)
		writeError(w, http.StatusConflict, "insufficient stock") // 409 = คำขอขัดกับสถานะปัจจุบัน
		return Item{}, false
	}
	if err != nil {
		serverError(w, err)
		return Item{}, false
	}
	return item, true
}

// createMovement จัดการ POST /api/items/{id}/movements -> รับเข้าหรือเบิกออก
func (s *itemStore) createMovement(w http.ResponseWriter, r *http.Request) {
	id, ok := ownedItemID(w, r, s.db)
	if !ok {
		return
	}

	var input struct {
		Type     string `json:"type"` // "in" | "out"
		Quantity int    `json:"quantity"`
		Note     string `json:"note"`
	}
	if err := json.NewDecoder(r.Body).Decode(&input); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON")
		return
	}

	// delta = จำนวนที่จะบวกเข้าไป (รับเข้า = บวก, เบิกออก = ลบ)
	var delta int
	switch input.Type {
	case "in":
		delta = input.Quantity
	case "out":
		delta = -input.Quantity
	default:
		writeError(w, http.StatusBadRequest, "type must be 'in' or 'out'")
		return
	}
	if input.Quantity <= 0 {
		writeError(w, http.StatusBadRequest, "quantity must be greater than 0")
		return
	}
	note, ok := readNote(w, input.Note)
	if !ok {
		return
	}

	tx, err := s.db.Begin(r.Context())
	if err != nil {
		serverError(w, err)
		return
	}
	defer tx.Rollback(r.Context())

	item, ok := takeStock(w, r, tx, id, delta)
	if !ok {
		return
	}
	if err := insertMovement(r, tx, item, input.Type, input.Quantity, note, nil); err != nil {
		serverError(w, err)
		return
	}
	if err := tx.Commit(r.Context()); err != nil {
		serverError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, item) // คืนสินค้าที่ยอดอัปเดตแล้ว
}

// transfer จัดการ POST /api/items/{id}/transfer -> โอนย้ายสินค้าไปอีกคลัง
//
//  1. ลดจำนวนที่คลังต้นทาง (ของไม่พอ = ยกเลิก)
//  2. หาสินค้าตัวเดียวกันที่คลังปลายทาง (เทียบ SKU ถ้ามี ไม่งั้นเทียบชื่อ) ไม่เจอ = สร้างให้ใหม่
//  3. เพิ่มจำนวนที่คลังปลายทาง
//  4. บันทึกประวัติทั้ง 2 ฝั่ง (โอนออก / โอนเข้า)
//
// ทั้งหมดอยู่ใน transaction เดียว: ของไม่มีทางหายกลางทาง หรืองอกขึ้นมาเอง
func (s *itemStore) transfer(w http.ResponseWriter, r *http.Request) {
	id, ok := ownedItemID(w, r, s.db)
	if !ok {
		return
	}
	var input struct {
		ToWarehouseID int    `json:"toWarehouseId"`
		Quantity      int    `json:"quantity"`
		Note          string `json:"note"`
	}
	if err := json.NewDecoder(r.Body).Decode(&input); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON")
		return
	}
	if input.Quantity <= 0 {
		writeError(w, http.StatusBadRequest, "quantity must be greater than 0")
		return
	}
	note, ok := readNote(w, input.Note)
	if !ok {
		return
	}
	if !checkWarehouse(w, r, s.db, input.ToWarehouseID) {
		return
	}

	tx, err := s.db.Begin(r.Context())
	if err != nil {
		serverError(w, err)
		return
	}
	defer tx.Rollback(r.Context())

	source, ok := takeStock(w, r, tx, id, -input.Quantity)
	if !ok {
		return
	}
	if source.WarehouseID == input.ToWarehouseID {
		writeError(w, http.StatusBadRequest, "cannot transfer to the same warehouse")
		return
	}

	// หาสินค้าคู่กันที่คลังปลายทาง แล้วบวกจำนวนเข้าไปเลยในคำสั่งเดียว
	target, err := scanItem(tx.QueryRow(r.Context(), `
		UPDATE items SET quantity = quantity + $3
		WHERE id = (
			SELECT id FROM items
			WHERE warehouse_id = $1 AND (CASE WHEN $2::text <> '' THEN sku = $2 ELSE sku = '' AND name = $4 END)
			LIMIT 1
		)
		RETURNING `+itemColumns,
		input.ToWarehouseID, source.SKU, input.Quantity, source.Name,
	))
	if errors.Is(err, pgx.ErrNoRows) {
		// ยังไม่มีที่คลังปลายทาง -> สร้างใหม่ (คัดลอกข้อมูลจากต้นทาง แต่ไม่คัดลอกไฟล์รูป)
		target, err = scanItem(tx.QueryRow(r.Context(), `
			INSERT INTO items (warehouse_id, name, sku, category, quantity, min_stock, model_shape)
			VALUES ($1, $2, $3, $4, $5, $6, $7)
			RETURNING `+itemColumns,
			input.ToWarehouseID, source.Name, source.SKU, source.Category, input.Quantity, source.MinStock, source.ModelShape,
		))
	}
	if err != nil {
		serverError(w, err)
		return
	}

	if err := insertMovement(r, tx, source, "transfer_out", input.Quantity, note, &target.WarehouseID); err != nil {
		serverError(w, err)
		return
	}
	if err := insertMovement(r, tx, target, "transfer_in", input.Quantity, note, &source.WarehouseID); err != nil {
		serverError(w, err)
		return
	}
	if err := tx.Commit(r.Context()); err != nil {
		serverError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, map[string]Item{"source": source, "target": target})
}

// movementStore อ่านประวัติ
type movementStore struct {
	db *pgxpool.Pool
}

// queryMovements ดึงประวัติของคลัง (ใช้ร่วมกันระหว่าง list กับ export CSV)
func queryMovements(r *http.Request, db *pgxpool.Pool, warehouseID int, movementType string, limit int) ([]Movement, error) {
	// LEFT JOIN = เอาชื่อผู้ใช้ / ชื่อคลังอีกฝั่งมาด้วย ถ้าถูกลบไปแล้ว แถวประวัติก็ยังอยู่ แค่ชื่อเป็น NULL
	// ($2 = '' OR m.type = $2) = กรองเฉพาะตอนที่ส่ง type มา
	rows, err := db.Query(r.Context(), `
		SELECT m.id, m.warehouse_id, m.item_id, m.item_name, m.type, m.quantity, m.balance_after, m.note,
		       u.name, rw.name, m.created_at
		FROM stock_movements m
		LEFT JOIN users u ON u.id = m.user_id
		LEFT JOIN warehouses rw ON rw.id = m.ref_warehouse_id
		WHERE m.warehouse_id = $1 AND ($2::text = '' OR m.type = $2)
		ORDER BY m.created_at DESC, m.id DESC
		LIMIT $3`,
		warehouseID, movementType, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	movements := make([]Movement, 0)
	for rows.Next() {
		var m Movement
		if err := rows.Scan(&m.ID, &m.WarehouseID, &m.ItemID, &m.ItemName, &m.Type, &m.Quantity, &m.BalanceAfter, &m.Note, &m.UserName, &m.RefWarehouseName, &m.CreatedAt); err != nil {
			return nil, err
		}
		movements = append(movements, m)
	}
	return movements, rows.Err()
}

// list จัดการ GET /api/movements?warehouseId=1&type=in&limit=50 -> ประวัติล่าสุดก่อน
// query string (?type=...) อ่านด้วย r.URL.Query().Get (คล้าย URLSearchParams)
func (s *movementStore) list(w http.ResponseWriter, r *http.Request) {
	warehouseID, ok := warehouseFromQuery(w, r, s.db)
	if !ok {
		return
	}
	movementType := r.URL.Query().Get("type") // ไม่ได้ส่งมา = "" = เอาทุกประเภท
	if movementType != "" && !movementTypes[movementType] {
		writeError(w, http.StatusBadRequest, "invalid type filter")
		return
	}

	limit := 100
	if v := r.URL.Query().Get("limit"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 1 || n > 500 {
			writeError(w, http.StatusBadRequest, "limit must be between 1 and 500")
			return
		}
		limit = n
	}

	movements, err := queryMovements(r, s.db, warehouseID, movementType, limit)
	if err != nil {
		serverError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, movements)
}
