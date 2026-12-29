package web

import (
	"bytes"
	"testing"
)

func TestCaseTextCannotLeaveItsElement(t *testing.T) {
	page, err := Fill([]byte(`{"name":"</script><img src=x onerror=alert(1)>"}`))
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(page, []byte("<img src=x")) || !bytes.Contains(page, []byte(`id="ackfork-case">{"name":"\u003c/script`)) {
		t.Fatal("case text reached the page as markup")
	}
}
