package main

// แดชบอร์ด: ตัวเลขสรุปของคลัง 1 คลัง ในคำขอเดียว
// (หน้าบ้านยิงครั้งเดียวได้ครบ ไม่ต้องยิงหลายเส้นแล้วมาคำนวณเอง)

import (
	"net/http"
	"time"
)

type dailyFlow struct {
	Date string `json:"date"` // "2026-12-29"
	In   int    `json:"in"`   // รับเข้า + ยอดตั้งต้น + โอนเข้า
	Out  int    `json:"out"`  // เบิกออก + โอนออก
}

type topItem struct {
	ItemName string `json:"itemName"`
	Moved    int    `json:"moved"` // จำนวนชิ้นที่เคลื่อนไหวรวม (เข้า + ออก)
}

type categorySummary struct {
	Category string `json:"category"` // "" = ไม่มีหมวดหมู่
	Items    int    `json:"items"`
	Quantity int    `json:"quantity"`
}

type dashboard struct {
	Items      int               `json:"items"`
	Quantity   int               `json:"quantity"`
	LowStock   int               `json:"lowStock"`
	OutOfStock int               `json:"outOfStock"`
	Daily      []dailyFlow       `json:"daily"`
	TopItems   []topItem         `json:"topItems"`
	Categories []categorySummary `json:"categories"`
	Recent     []Movement        `json:"recent"`
}

// get จัดการ GET /api/dashboard?warehouseId=1
func (s *movementStore) dashboard(w http.ResponseWriter, r *http.Request) {
	warehouseID, ok := warehouseFromQuery(w, r, s.db)
	if !ok {
		return
	}
	ctx := r.Context()
	d := dashboard{Daily: []dailyFlow{}, TopItems: []topItem{}, Categories: []categorySummary{}}

	// 1) ตัวเลขรวม: ใช้ FILTER นับหลายเงื่อนไขใน query เดียว
	err := s.db.QueryRow(ctx, `
		SELECT count(*), COALESCE(sum(quantity), 0),
		       count(*) FILTER (WHERE quantity <= min_stock),
		       count(*) FILTER (WHERE quantity = 0)
		FROM items WHERE warehouse_id = $1`, warehouseID,
	).Scan(&d.Items, &d.Quantity, &d.LowStock, &d.OutOfStock)
	if err != nil {
		serverError(w, err)
		return
	}

	// 2) เข้า/ออกรายวัน 7 วันล่าสุด
	// generate_series สร้างวันที่ครบ 7 วัน (วันที่ไม่มีรายการก็ยังขึ้น เป็น 0) แล้ว LEFT JOIN กับประวัติ
	// AT TIME ZONE 'Asia/Bangkok' = ตัดวันตามเวลาไทย (database เก็บเวลาเป็น UTC)
	rows, err := s.db.Query(ctx, `
		WITH days AS (
			SELECT generate_series((now() AT TIME ZONE 'Asia/Bangkok')::date - 6,
			                       (now() AT TIME ZONE 'Asia/Bangkok')::date, interval '1 day')::date AS day
		)
		SELECT days.day,
		       COALESCE(sum(m.quantity) FILTER (WHERE m.type IN ('in', 'initial', 'transfer_in')), 0),
		       COALESCE(sum(m.quantity) FILTER (WHERE m.type IN ('out', 'transfer_out')), 0)
		FROM days
		LEFT JOIN stock_movements m
		       ON m.warehouse_id = $1 AND (m.created_at AT TIME ZONE 'Asia/Bangkok')::date = days.day
		GROUP BY days.day ORDER BY days.day`, warehouseID)
	if err != nil {
		serverError(w, err)
		return
	}
	for rows.Next() {
		var day time.Time
		var f dailyFlow
		if err := rows.Scan(&day, &f.In, &f.Out); err != nil {
			rows.Close()
			serverError(w, err)
			return
		}
		f.Date = day.Format("2006-01-02")
		d.Daily = append(d.Daily, f)
	}
	rows.Close()

	// 3) สินค้าที่เคลื่อนไหวเยอะสุด 5 อันดับใน 7 วัน
	rows, err = s.db.Query(ctx, `
		SELECT item_name, sum(quantity) AS moved
		FROM stock_movements
		WHERE warehouse_id = $1 AND created_at >= now() - interval '7 days' AND type <> 'initial'
		GROUP BY item_name ORDER BY moved DESC LIMIT 5`, warehouseID)
	if err != nil {
		serverError(w, err)
		return
	}
	for rows.Next() {
		var t topItem
		if err := rows.Scan(&t.ItemName, &t.Moved); err != nil {
			rows.Close()
			serverError(w, err)
			return
		}
		d.TopItems = append(d.TopItems, t)
	}
	rows.Close()

	// 4) สรุปตามหมวดหมู่
	rows, err = s.db.Query(ctx, `
		SELECT category, count(*), COALESCE(sum(quantity), 0)
		FROM items WHERE warehouse_id = $1
		GROUP BY category ORDER BY sum(quantity) DESC`, warehouseID)
	if err != nil {
		serverError(w, err)
		return
	}
	for rows.Next() {
		var c categorySummary
		if err := rows.Scan(&c.Category, &c.Items, &c.Quantity); err != nil {
			rows.Close()
			serverError(w, err)
			return
		}
		d.Categories = append(d.Categories, c)
	}
	rows.Close()

	// 5) รายการล่าสุด 5 รายการ (ใช้ฟังก์ชันเดียวกับหน้าประวัติ)
	if d.Recent, err = queryMovements(r, s.db, warehouseID, "", 5); err != nil {
		serverError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, d)
}
