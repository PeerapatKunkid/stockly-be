package main

import (
	"encoding/json"
	"errors"
	"log"
	"net/http"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
)

// Item คือสินค้า 1 ชิ้นในคลัง
// struct tag `json:"..."` บอกชื่อ key ตอนแปลงเป็น JSON (ให้ตรงกับ type Item ฝั่ง FE)
// ชื่อ field ต้องขึ้นต้นด้วยตัวพิมพ์ใหญ่ ไม่งั้น encoding/json จะมองไม่เห็น
type Item struct {
	ID          int    `json:"id"`
	WarehouseID int    `json:"warehouseId"` // อยู่ในคลังไหน
	Name        string `json:"name"`
	SKU         string `json:"sku"`      // รหัสสินค้า (ว่างได้, ห้ามซ้ำในคลังเดียวกัน)
	Category    string `json:"category"` // หมวดหมู่ (ข้อความอิสระ เช่น "บรรจุภัณฑ์")
	Quantity    int    `json:"quantity"`
	MinStock    int    `json:"minStock"` // จุดสั่งซื้อ: เหลือ <= ค่านี้ = ใกล้หมด

	// รูป + 3D (ดู media.go)
	ImageURL   *string `json:"imageUrl"`   // URL รูปสินค้า, null = ยังไม่มีรูป
	ModelURL   *string `json:"modelUrl"`   // URL โมเดล .glb, null = ใช้ 3D ที่สร้างจากรูปทรงแทน
	ModelShape string  `json:"modelShape"` // รูปทรงสำหรับสร้าง 3D อัตโนมัติ

	// ชื่อไฟล์จริงใน uploads/ ใช้ภายในหลังบ้านเท่านั้น
	// ชื่อ field ขึ้นต้นตัวเล็ก = encoding/json มองไม่เห็น ไม่ถูกส่งออกไปใน JSON (หน้าบ้านใช้ URL ด้านบนแทน)
	imageFile *string
	modelFile *string
}

// defaultMinStock ใช้ตอนสร้างสินค้าโดยไม่ได้ส่ง minStock มา (ตรงกับ DEFAULT ใน schema.sql)
const defaultMinStock = 20

// itemColumns คอลัมน์ที่ SELECT / RETURNING ทุกครั้ง ต้องเรียงตรงกับ scanItem
const itemColumns = `id, warehouse_id, name, sku, category, quantity, min_stock, image_file, model_file, model_shape`

// scanItem อ่าน 1 แถวเป็น Item (ใช้ได้ทั้งกับ QueryRow และ rows ใน for loop)
func scanItem(row pgx.Row) (Item, error) {
	var item Item
	err := row.Scan(&item.ID, &item.WarehouseID, &item.Name, &item.SKU, &item.Category, &item.Quantity, &item.MinStock, &item.imageFile, &item.modelFile, &item.ModelShape)
	// แปลงชื่อไฟล์เป็น URL ที่ browser เปิดได้ (เส้น GET /uploads/... ใน main.go)
	item.ImageURL = fileURL(item.imageFile)
	item.ModelURL = fileURL(item.modelFile)
	return item, err
}

// itemStore อ่าน/เขียนสินค้าในตาราง items ของ PostgreSQL
type itemStore struct {
	db        *pgxpool.Pool
	uploadDir string // โฟลเดอร์เก็บไฟล์รูป/โมเดล
}

// เรื่องสำคัญ: ใส่ค่าใน SQL ด้วย $1, $2 เสมอ ห้ามต่อ string เอง
//
//	❌ "DELETE FROM items WHERE id = " + idจากผู้ใช้   -> โดน SQL injection ได้
//	✅ db.Exec(ctx, "DELETE FROM items WHERE id = $1", id) -> database แยกค่าออกจากคำสั่งให้
//
// r.Context() = ถ้าผู้ใช้ปิดหน้าเว็บกลางคัน query จะถูกยกเลิกตามไปด้วย

// isUniqueViolation = database ปฏิเสธเพราะค่าซ้ำ (UNIQUE) เช่น SKU ซ้ำในคลังเดียวกัน
// รหัส 23505 เป็นรหัสมาตรฐานของ PostgreSQL
func isUniqueViolation(err error) bool {
	var pgErr *pgconn.PgError
	return errors.As(err, &pgErr) && pgErr.Code == "23505"
}

// queryItems รัน SELECT แล้วแปลงทุกแถวเป็น []Item (ใช้ร่วมกันระหว่าง list กับ lowStock)
// sql ต้องเป็นค่าคงที่ที่เราเขียนเองเท่านั้น ห้ามเอาค่าจากผู้ใช้มาต่อ (ค่าจากผู้ใช้ส่งผ่าน args)
func (s *itemStore) queryItems(w http.ResponseWriter, r *http.Request, sql string, args ...any) {
	rows, err := s.db.Query(r.Context(), sql, args...)
	if err != nil {
		serverError(w, err)
		return
	}
	defer rows.Close() // defer = ทำตอนฟังก์ชันจบ (คล้าย finally)

	// make(..., 0) = slice ว่างที่ไม่ใช่ nil -> แปลงเป็น JSON ได้ [] (ถ้า nil จะได้ null)
	items := make([]Item, 0)
	for rows.Next() { // วนทีละแถว
		item, err := scanItem(rows)
		if err != nil {
			serverError(w, err)
			return
		}
		items = append(items, item)
	}
	if err := rows.Err(); err != nil {
		serverError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, items)
}

// list จัดการ GET /api/items?warehouseId=1 -> สินค้าทั้งหมดในคลังนั้น
func (s *itemStore) list(w http.ResponseWriter, r *http.Request) {
	warehouseID, ok := warehouseFromQuery(w, r, s.db)
	if !ok {
		return
	}
	s.queryItems(w, r, `SELECT `+itemColumns+` FROM items WHERE warehouse_id = $1 ORDER BY id`, warehouseID)
}

// lowStock จัดการ GET /api/items/low-stock?warehouseId=1 -> เฉพาะสินค้าที่ถึงจุดสั่งซื้อแล้ว
// ให้ database กรองให้ (WHERE) ดีกว่าดึงมาทั้งหมดแล้วกรองเอง เพราะส่งข้อมูลน้อยกว่า
func (s *itemStore) lowStock(w http.ResponseWriter, r *http.Request) {
	warehouseID, ok := warehouseFromQuery(w, r, s.db)
	if !ok {
		return
	}
	s.queryItems(w, r, `
		SELECT `+itemColumns+` FROM items
		WHERE warehouse_id = $1 AND quantity <= min_stock
		ORDER BY quantity, name`, warehouseID)
}

// create จัดการ POST /api/items -> เพิ่มสินค้าใหม่ + บันทึกยอดตั้งต้นลงประวัติ
func (s *itemStore) create(w http.ResponseWriter, r *http.Request) {
	// struct สำหรับรับ body โดยเฉพาะ ไม่มี ID เพราะ database เป็นคนกำหนด id เอง (SERIAL)
	// MinStock เป็น pointer (*int): ไม่ได้ส่งมา = nil (แยกออกจากการส่ง 0 มาจริงๆ ได้)
	var input struct {
		WarehouseID int    `json:"warehouseId"`
		Name        string `json:"name"`
		SKU         string `json:"sku"`
		Category    string `json:"category"`
		Quantity    int    `json:"quantity"`
		MinStock    *int   `json:"minStock"`
	}
	// อ่าน body แล้วแปลงเป็น struct (คล้าย await res.json())
	if err := json.NewDecoder(r.Body).Decode(&input); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON")
		return
	}
	input.Name = strings.TrimSpace(input.Name)
	input.SKU = strings.ToUpper(strings.TrimSpace(input.SKU)) // SKU ตัวพิมพ์ใหญ่เสมอ ค้นหา/เทียบง่าย
	input.Category = strings.TrimSpace(input.Category)
	minStock := defaultMinStock
	if input.MinStock != nil {
		minStock = *input.MinStock
	}
	// validate ก่อนส่งให้ database จะได้ตอบ error ที่อ่านรู้เรื่อง
	if input.Name == "" || input.Quantity < 0 || minStock < 0 {
		writeError(w, http.StatusBadRequest, "name is required, quantity and minStock must be >= 0")
		return
	}
	if !checkWarehouse(w, r, s.db, input.WarehouseID) {
		return
	}

	// transaction = หลายคำสั่งที่ต้อง "สำเร็จพร้อมกัน หรือไม่เกิดขึ้นเลย"
	// ถ้าเพิ่มสินค้าสำเร็จแต่บันทึกประวัติพัง -> Rollback ยกเลิกการเพิ่มสินค้าด้วย ข้อมูลไม่ครึ่งๆ กลางๆ
	tx, err := s.db.Begin(r.Context())
	if err != nil {
		serverError(w, err)
		return
	}
	// Rollback หลัง Commit แล้วจะไม่ทำอะไร เลยใส่ defer ไว้กันลืมได้เลย (เหมือน finally)
	defer tx.Rollback(r.Context())

	// RETURNING = INSERT เสร็จแล้วคืนแถวที่เพิ่งสร้างกลับมาเลย (ได้ id ใหม่ไม่ต้อง SELECT ซ้ำ)
	item, err := scanItem(tx.QueryRow(r.Context(), `
		INSERT INTO items (warehouse_id, name, sku, category, quantity, min_stock) VALUES ($1, $2, $3, $4, $5, $6)
		RETURNING `+itemColumns,
		input.WarehouseID, input.Name, input.SKU, input.Category, input.Quantity, minStock,
	))
	if isUniqueViolation(err) {
		writeError(w, http.StatusConflict, "sku already exists in this warehouse")
		return
	}
	if err != nil {
		serverError(w, err)
		return
	}

	if item.Quantity > 0 {
		if err := insertMovement(r, tx, item, "initial", item.Quantity, "", nil); err != nil {
			serverError(w, err)
			return
		}
	}

	if err := tx.Commit(r.Context()); err != nil {
		serverError(w, err)
		return
	}
	// 201 Created + คืน item ที่สร้าง
	writeJSON(w, http.StatusCreated, item)
}

// update จัดการ PATCH /api/items/{id} -> แก้ชื่อ / SKU / หมวดหมู่ / จุดสั่งซื้อ / รูปทรง 3D
//
// PATCH = แก้เฉพาะ field ที่ส่งมา (ต่างจาก PUT ที่ต้องส่งมาครบทุก field)
// จำนวนสินค้า (quantity) แก้ตรงนี้ไม่ได้ ต้องผ่านรับเข้า/เบิกออก ประวัติจะได้ครบทุกครั้งที่ยอดเปลี่ยน
func (s *itemStore) update(w http.ResponseWriter, r *http.Request) {
	id, ok := ownedItemID(w, r, s.db)
	if !ok {
		return
	}

	// pointer = "ส่งมาหรือไม่ได้ส่ง" (คล้าย optional field `name?: string` ใน TypeScript)
	var input struct {
		Name       *string `json:"name"`
		SKU        *string `json:"sku"`
		Category   *string `json:"category"`
		MinStock   *int    `json:"minStock"`
		ModelShape *string `json:"modelShape"`
	}
	if err := json.NewDecoder(r.Body).Decode(&input); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON")
		return
	}
	if input.Name == nil && input.SKU == nil && input.Category == nil && input.MinStock == nil && input.ModelShape == nil {
		writeError(w, http.StatusBadRequest, "nothing to update")
		return
	}
	if input.Name != nil {
		trimmed := strings.TrimSpace(*input.Name)
		if trimmed == "" {
			writeError(w, http.StatusBadRequest, "name cannot be empty")
			return
		}
		input.Name = &trimmed
	}
	if input.SKU != nil {
		sku := strings.ToUpper(strings.TrimSpace(*input.SKU))
		input.SKU = &sku
	}
	if input.Category != nil {
		category := strings.TrimSpace(*input.Category)
		input.Category = &category
	}
	if input.MinStock != nil && *input.MinStock < 0 {
		writeError(w, http.StatusBadRequest, "minStock must be >= 0")
		return
	}
	if input.ModelShape != nil && !validShapes[*input.ModelShape] {
		writeError(w, http.StatusBadRequest, "invalid model shape")
		return
	}

	// pointer ที่เป็น nil จะกลายเป็น NULL ใน SQL
	// COALESCE($2, name) = ถ้า $2 เป็น NULL (ไม่ได้ส่งมา) ใช้ค่าเดิมในตาราง
	item, err := scanItem(s.db.QueryRow(r.Context(), `
		UPDATE items SET
			name        = COALESCE($2, name),
			sku         = COALESCE($3, sku),
			category    = COALESCE($4, category),
			min_stock   = COALESCE($5, min_stock),
			model_shape = COALESCE($6, model_shape)
		WHERE id = $1
		RETURNING `+itemColumns,
		id, input.Name, input.SKU, input.Category, input.MinStock, input.ModelShape,
	))
	if isUniqueViolation(err) {
		writeError(w, http.StatusConflict, "sku already exists in this warehouse")
		return
	}
	if err != nil {
		serverError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, item)
}

// delete จัดการ DELETE /api/items/{id} -> ลบสินค้า
// ประวัติของสินค้านี้ไม่หาย (schema ตั้ง ON DELETE SET NULL ไว้)
func (s *itemStore) delete(w http.ResponseWriter, r *http.Request) {
	id, ok := ownedItemID(w, r, s.db)
	if !ok {
		return
	}

	// RETURNING ชื่อไฟล์ เพื่อลบไฟล์รูป/โมเดลทิ้งตามไปด้วย (ไม่งั้นไฟล์ค้างในดิสก์ไปเรื่อยๆ)
	var imageFile, modelFile *string
	err := s.db.QueryRow(r.Context(),
		`DELETE FROM items WHERE id = $1 RETURNING image_file, model_file`, id,
	).Scan(&imageFile, &modelFile)
	if errors.Is(err, pgx.ErrNoRows) {
		writeError(w, http.StatusNotFound, "item not found")
		return
	}
	if err != nil {
		serverError(w, err)
		return
	}
	s.removeFile(imageFile)
	s.removeFile(modelFile)
	w.WriteHeader(http.StatusNoContent) // 204 = สำเร็จ แต่ไม่มี body
}

// serverError ใช้ตอน database มีปัญหา
// log รายละเอียดไว้ดูเองใน terminal แต่ตอบผู้ใช้แค่ข้อความกลางๆ (ไม่เปิดเผยโครงสร้างระบบ)
func serverError(w http.ResponseWriter, err error) {
	log.Printf("ERROR: %v", err)
	writeError(w, http.StatusInternalServerError, "internal server error")
}
