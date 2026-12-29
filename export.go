package main

// ดาวน์โหลดข้อมูลเป็นไฟล์ CSV (เปิดใน Excel / Google Sheets ได้)

import (
	"encoding/csv"
	"fmt"
	"net/http"
	"strconv"
	"time"
)

// writeCSV ส่งไฟล์ CSV กลับไปให้ browser ดาวน์โหลด
func writeCSV(w http.ResponseWriter, filename string, header []string, rows [][]string) {
	w.Header().Set("Content-Type", "text/csv; charset=utf-8")
	// attachment = บอก browser ว่า "ดาวน์โหลด" ไม่ใช่เปิดแสดงในหน้า
	w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="%s"`, filename))
	// BOM (3 ไบต์พิเศษ) ทำให้ Excel รู้ว่าไฟล์เป็น UTF-8 ภาษาไทยจะไม่เพี้ยน
	w.Write([]byte("\xEF\xBB\xBF"))
	cw := csv.NewWriter(w) // csv.Writer ใส่เครื่องหมายคำพูด/escape ให้เองเวลามี , หรือ " ในข้อมูล
	cw.Write(header)
	cw.WriteAll(rows) // WriteAll เรียก Flush ให้ด้วย
}

func stockStatus(quantity, minStock int) string {
	switch {
	case quantity == 0:
		return "หมด"
	case quantity <= minStock:
		return "ใกล้หมด"
	default:
		return "พร้อมขาย"
	}
}

// exportItems จัดการ GET /api/items/export?warehouseId=1
func (s *itemStore) exportItems(w http.ResponseWriter, r *http.Request) {
	warehouseID, ok := warehouseFromQuery(w, r, s.db)
	if !ok {
		return
	}
	rows, err := s.db.Query(r.Context(), `SELECT `+itemColumns+` FROM items WHERE warehouse_id = $1 ORDER BY id`, warehouseID)
	if err != nil {
		serverError(w, err)
		return
	}
	defer rows.Close()

	var data [][]string
	for rows.Next() {
		it, err := scanItem(rows)
		if err != nil {
			serverError(w, err)
			return
		}
		data = append(data, []string{
			strconv.Itoa(it.ID), it.SKU, it.Name, it.Category,
			strconv.Itoa(it.Quantity), strconv.Itoa(it.MinStock), stockStatus(it.Quantity, it.MinStock),
		})
	}
	if err := rows.Err(); err != nil {
		serverError(w, err)
		return
	}
	writeCSV(w, fmt.Sprintf("stockly-items-%s.csv", time.Now().Format("20060102")),
		[]string{"รหัส", "SKU", "ชื่อสินค้า", "หมวดหมู่", "คงเหลือ", "จุดสั่งซื้อ", "สถานะ"}, data)
}

var movementLabels = map[string]string{
	"initial": "ยอดตั้งต้น", "in": "รับเข้า", "out": "เบิกออก", "transfer_in": "โอนเข้า", "transfer_out": "โอนออก",
}

// exportMovements จัดการ GET /api/movements/export?warehouseId=1
func (s *movementStore) exportMovements(w http.ResponseWriter, r *http.Request) {
	warehouseID, ok := warehouseFromQuery(w, r, s.db)
	if !ok {
		return
	}
	movements, err := queryMovements(r, s.db, warehouseID, "", 500)
	if err != nil {
		serverError(w, err)
		return
	}
	bangkok := time.FixedZone("ICT", 7*60*60) // เวลาไทย (UTC+7)
	data := make([][]string, 0, len(movements))
	for _, m := range movements {
		user, ref := "", ""
		if m.UserName != nil {
			user = *m.UserName
		}
		if m.RefWarehouseName != nil {
			ref = *m.RefWarehouseName
		}
		data = append(data, []string{
			m.CreatedAt.In(bangkok).Format("2006-01-02 15:04"), movementLabels[m.Type], m.ItemName,
			strconv.Itoa(m.Quantity), strconv.Itoa(m.BalanceAfter), ref, user, m.Note,
		})
	}
	writeCSV(w, fmt.Sprintf("stockly-history-%s.csv", time.Now().Format("20060102")),
		[]string{"เวลา", "ประเภท", "สินค้า", "จำนวน", "คงเหลือ", "คลังต้นทาง/ปลายทาง", "ผู้ทำรายการ", "หมายเหตุ"}, data)
}
