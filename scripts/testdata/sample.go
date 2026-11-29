package sample

// A comment line.
import "fmt"

/* A block
   comment */
func main() {
	fmt.Println("// not a comment") // trailing comment
	/* one-line block */
}
