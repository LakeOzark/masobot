package main
import ("fmt"; "database/sql"; "github.com/crustaison/masobot/internal/adapter"; _ "modernc.org/sqlite")
func main() {
  db,_ := sql.Open("sqlite", ":memory:")
  k,_ := adapter.NewKalshi(db)
  st, body, err := k.Get("/markets?status=open&limit=200")
  if err != nil { fmt.Println("err:", err); return }
  m := min(800, len(body))
  fmt.Printf("status: %d  body[:%d]: %s\n", st, m, string(body)[:m])
}
func min(a, b int) int { if a < b { return a }; return b }
