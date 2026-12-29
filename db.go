package main

import (
	"context"
	_ "embed" // ใช้ //go:embed ฝังไฟล์เข้าไปในโปรแกรม
	"fmt"

	"github.com/jackc/pgx/v5/pgxpool"
	"golang.org/x/crypto/bcrypt"
)

// ฝังเนื้อหาของ schema.sql ลงในตัวแปรนี้ตอน build
// (ได้ไฟล์ .exe ไฟล์เดียว ไม่ต้องพก schema.sql ไปด้วย)
//
//go:embed schema.sql
var schemaSQL string

// connectDB เปิดการเชื่อมต่อกับ PostgreSQL
// pool = กลุ่ม connection ที่เปิดค้างไว้ หลาย request ใช้ร่วมกันได้พร้อมกัน
// (ไม่ต้องเปิด-ปิด connection ใหม่ทุก request ซึ่งช้า)
func connectDB(ctx context.Context, databaseURL string) (*pgxpool.Pool, error) {
	pool, err := pgxpool.New(ctx, databaseURL)
	if err != nil {
		return nil, err
	}
	// pgxpool.New ยังไม่ได้ต่อจริง Ping เพื่อเช็คว่าต่อได้ตั้งแต่ตอนเปิด server
	if err := pool.Ping(ctx); err != nil {
		pool.Close()
		return nil, fmt.Errorf("cannot connect to database (is `docker compose up -d` running?): %w", err)
	}
	return pool, nil
}

// migrate สร้างตารางตาม schema.sql
// (โปรเจกต์ใหญ่จะใช้เครื่องมือ migration เช่น golang-migrate เพื่อเก็บประวัติการแก้ตาราง)
func migrate(ctx context.Context, db *pgxpool.Pool) error {
	_, err := db.Exec(ctx, schemaSQL)
	return err
}

// seed ใส่ข้อมูลตัวอย่าง (ทำครั้งเดียว มีข้อมูลแล้วจะข้าม)
func seed(ctx context.Context, db *pgxpool.Pool) error {
	// ผู้ใช้ตัวอย่าง: ON CONFLICT DO NOTHING = มี username นี้แล้วก็ไม่ต้องใส่ซ้ำ
	hash, err := bcrypt.GenerateFromPassword([]byte("admin123"), bcrypt.DefaultCost)
	if err != nil {
		return err
	}
	_, err = db.Exec(ctx, `
		INSERT INTO users (username, name, password_hash)
		VALUES ($1, $2, $3)
		ON CONFLICT (username) DO NOTHING`,
		"admin", "Admin", string(hash))
	if err != nil {
		return err
	}

	// คลังแรกของ admin (database ใหม่ยังไม่มีคลัง เพราะตอน migrate ยังไม่มี user)
	_, err = db.Exec(ctx, `
		INSERT INTO warehouses (owner_id, name, district)
		SELECT id, 'คลังหลัก', 'บางรัก' FROM users
		WHERE username = 'admin' AND NOT EXISTS (SELECT 1 FROM warehouses w WHERE w.owner_id = users.id)`)
	if err != nil {
		return err
	}

	// สินค้าตัวอย่าง: ใส่เฉพาะตอนตารางว่าง (ใส่ในคลังแรกของ admin)
	_, err = db.Exec(ctx, `
		INSERT INTO items (warehouse_id, name, quantity)
		SELECT (SELECT min(w.id) FROM warehouses w JOIN users u ON u.id = w.owner_id WHERE u.username = 'admin'), v.name, v.qty
		FROM (VALUES ('Cardboard box', 120), ('Packing tape', 45), ('Bubble wrap', 8)) AS v(name, qty)
		WHERE NOT EXISTS (SELECT 1 FROM items)`)
	if err != nil {
		return err
	}

	// SKU + หมวดหมู่ของสินค้าตัวอย่าง (เติมเฉพาะตัวที่ยังไม่มี SKU)
	_, err = db.Exec(ctx, `
		UPDATE items SET sku = v.sku, category = 'บรรจุภัณฑ์'
		FROM (VALUES ('Cardboard box', 'PKG-BOX-01'), ('Packing tape', 'PKG-TAPE-01'), ('Bubble wrap', 'PKG-BUB-01')) AS v(name, sku)
		WHERE items.name = v.name AND items.sku = ''
		  AND NOT EXISTS (SELECT 1 FROM items i2 WHERE i2.warehouse_id = items.warehouse_id AND i2.sku = v.sku)`)
	if err != nil {
		return err
	}

	// รูปทรง 3D ของสินค้าตัวอย่าง (แก้เฉพาะตัวที่ยังเป็นค่าเริ่มต้น 'box' ผู้ใช้เปลี่ยนเองแล้วจะไม่ไปทับ)
	_, err = db.Exec(ctx, `
		UPDATE items SET model_shape = v.shape
		FROM (VALUES ('Packing tape', 'roll'), ('Bubble wrap', 'sheet')) AS v(name, shape)
		WHERE items.name = v.name AND items.model_shape = 'box'`)
	return err
}
