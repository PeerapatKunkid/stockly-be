package main

// โครงสร้างไฟล์ (ทุกไฟล์อยู่ใน package main เดียวกัน เรียกใช้กันได้เลยไม่ต้อง import)
//   main.go             จุดเริ่มต้น + ประกาศ route
//   db.go               เชื่อมต่อ PostgreSQL, สร้างตาราง, ใส่ข้อมูลตัวอย่าง
//   schema.sql          โครงสร้างตาราง
//   auth.go             login / refresh / logout + สร้าง/ตรวจ token
//   terms.go            ข้อกำหนดและเงื่อนไข + middleware requireTerms
//   items.go            CRUD สินค้า + สินค้าใกล้หมด
//   warehouses.go       คลังสินค้า (1 คนมีหลายคลัง) + ตัวช่วยเช็คสิทธิ์
//   districts.go        รายชื่อ 50 เขตของกรุงเทพฯ
//   movements.go        รับเข้า / เบิกออก / โอนย้ายระหว่างคลัง + ประวัติ
//   dashboard.go        ตัวเลขสรุปของคลัง
//   export.go           ดาวน์โหลด CSV
//   media.go            อัปโหลดรูปสินค้า / โมเดล 3D + เสิร์ฟไฟล์ใน uploads/
//   middleware.go       logRequests, requireAuth
//   helpers.go          writeJSON, writeError
//   docker-compose.yml  รัน PostgreSQL

import (
	"context"
	"log"
	"net/http"
	"os"
)

// getEnv อ่าน environment variable ถ้าไม่ได้ตั้งไว้ใช้ค่า fallback
func getEnv(key, fallback string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return fallback
}

func main() {
	ctx := context.Background()

	// ค่าตั้งค่าต่างๆ อ่านจาก environment variable (production ต้องตั้งเอง ห้ามใช้ค่า dev)
	// ค่า dev ตรงกับ docker-compose.yml
	databaseURL := getEnv("DATABASE_URL", "postgres://stockly:stockly@localhost:5432/stockly?sslmode=disable")
	// secret ใช้เซ็น JWT ต้องเป็นความลับ ห้าม commit ลง git
	secret := getEnv("JWT_SECRET", "dev-secret-change-me")
	if os.Getenv("JWT_SECRET") == "" {
		log.Println("WARNING: JWT_SECRET not set, using dev secret")
	}

	// --- database ---
	db, err := connectDB(ctx, databaseURL)
	if err != nil {
		log.Fatal(err)
	}
	defer db.Close()

	if err := migrate(ctx, db); err != nil {
		log.Fatalf("migrate: %v", err)
	}
	if err := seed(ctx, db); err != nil {
		log.Fatalf("seed: %v", err)
	}
	log.Println("database ready")

	auth := &authService{db: db, jwtSecret: []byte(secret)}
	// โฟลเดอร์เก็บไฟล์ที่อัปโหลด (ไม่ commit ลง git ดู .gitignore)
	uploadDir := getEnv("UPLOAD_DIR", "uploads")
	items := &itemStore{db: db, uploadDir: uploadDir}
	movements := &movementStore{db: db}
	warehouses := &warehouseStore{db: db, items: items}

	// mux = router ดูว่า request เข้ามาด้วย method + path อะไร แล้วส่งให้ handler ที่ตรงกัน
	// รูปแบบ "METHOD /path/{param}" ใช้ได้ตั้งแต่ Go 1.22
	mux := http.NewServeMux()

	// --- เส้นที่ไม่ต้อง login (public) ---
	mux.HandleFunc("POST /api/auth/login", auth.login)
	mux.HandleFunc("POST /api/auth/refresh", auth.refresh)
	mux.HandleFunc("POST /api/auth/logout", auth.logout)

	// --- เส้นที่ต้อง login (ห่อด้วย requireAuth) ---
	// protected ช่วยให้เขียนสั้นลง: แปลง handler ธรรมดาให้ต้องผ่านการตรวจ token ก่อน
	protected := func(h http.HandlerFunc) http.Handler { return auth.requireAuth(h) }

	// เส้นเหล่านี้ต้อง login แต่ยังไม่ต้องยอมรับ terms (ไม่งั้นจะไม่มีทางอ่านและกดยอมรับได้)
	mux.Handle("GET /api/auth/me", protected(auth.me))
	mux.Handle("GET /api/terms", protected(auth.getTerms))
	mux.Handle("POST /api/auth/accept-terms", protected(auth.acceptTerms))

	// --- เส้นข้อมูลคลัง: ต้อง login + ยอมรับ terms แล้ว ---
	// ลำดับสำคัญ: requireAuth ทำก่อน (รู้ว่าเป็นใคร) แล้วค่อย requireTerms (เช็คว่ายอมรับแล้วหรือยัง)
	app := func(h http.HandlerFunc) http.Handler { return auth.requireAuth(auth.requireTerms(h)) }

	// คลังสินค้า
	mux.Handle("GET /api/warehouses", app(warehouses.list))
	mux.Handle("POST /api/warehouses", app(warehouses.create))
	mux.Handle("PATCH /api/warehouses/{id}", app(warehouses.update))
	mux.Handle("DELETE /api/warehouses/{id}", app(warehouses.delete))
	mux.Handle("GET /api/dashboard", app(movements.dashboard))

	// สินค้า (เส้นที่เป็นรายการต้องส่ง ?warehouseId= มาด้วย)
	mux.Handle("GET /api/items", app(items.list))
	mux.Handle("GET /api/items/export", app(items.exportItems))
	mux.Handle("GET /api/items/low-stock", app(items.lowStock))
	mux.Handle("POST /api/items", app(items.create))
	mux.Handle("PATCH /api/items/{id}", app(items.update))
	mux.Handle("DELETE /api/items/{id}", app(items.delete))
	mux.Handle("POST /api/items/{id}/movements", app(items.createMovement))
	mux.Handle("POST /api/items/{id}/transfer", app(items.transfer))
	mux.Handle("GET /api/movements", app(movements.list))
	mux.Handle("GET /api/movements/export", app(movements.exportMovements))

	// รูป / โมเดล 3D ของสินค้า
	mux.Handle("POST /api/items/{id}/image", app(items.uploadImage))
	mux.Handle("DELETE /api/items/{id}/image", app(items.deleteImage))
	mux.Handle("POST /api/items/{id}/model", app(items.uploadModel))
	mux.Handle("DELETE /api/items/{id}/model", app(items.deleteModel))

	// ไฟล์ที่อัปโหลด: เปิดดูได้โดยไม่ต้อง login (เหตุผลอยู่ใน media.go)
	mux.Handle("GET /uploads/", serveUploads(uploadDir))

	addr := ":" + getEnv("PORT", "8080")
	log.Printf("stockly-be listening on http://localhost%s", addr)
	log.Println("demo login -> username: admin / password: admin123")
	// ห่อ mux ด้วย logRequests ทุก request จะผ่าน middleware ก่อน
	// ListenAndServe รันค้างไว้ตลอด, เปิดไม่ได้ (เช่น port ถูกใช้) log.Fatal จะพิมพ์ error แล้วปิดโปรแกรม
	log.Fatal(http.ListenAndServe(addr, logRequests(mux)))
}
