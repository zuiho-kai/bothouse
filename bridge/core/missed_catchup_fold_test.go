package core

import "testing"

// Three or more posts made while the bridge was down are folded into one turn; their
// attachments must stay in the order they were posted, like their text does.
func TestFoldMissed_KeepsAttachmentOrder(t *testing.T) {
	e := &Engine{}
	mk := func(id string) *Message {
		return &Message{
			MessageID: id,
			Content:   "text " + id,
			Images:    []ImageAttachment{{FileName: id + ".png"}},
			Files:     []FileAttachment{{FileName: id + ".pdf"}},
		}
	}
	m := e.foldMissed([]*Message{mk("1"), mk("2"), mk("3")})

	var imgs, files []string
	for _, im := range m.Images {
		imgs = append(imgs, im.FileName)
	}
	for _, f := range m.Files {
		files = append(files, f.FileName)
	}
	wantImgs := []string{"1.png", "2.png", "3.png"}
	wantFiles := []string{"1.pdf", "2.pdf", "3.pdf"}
	if len(imgs) != 3 || imgs[0] != wantImgs[0] || imgs[1] != wantImgs[1] || imgs[2] != wantImgs[2] {
		t.Fatalf("images = %v, want %v", imgs, wantImgs)
	}
	if len(files) != 3 || files[0] != wantFiles[0] || files[1] != wantFiles[1] || files[2] != wantFiles[2] {
		t.Fatalf("files = %v, want %v", files, wantFiles)
	}
}
