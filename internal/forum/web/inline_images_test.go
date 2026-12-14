package web

import (
	"errors"
	"slices"
	"testing"
)

func TestInlineImageKeys(t *testing.T) {
	body := `![截图](/assets/uploads/inline-first.png)
![重复引用](/assets/uploads/inline-first.png?size=full)
![外站](https://example.org/assets/uploads/inline-other.jpg)

[login]
![需要登录](/assets/uploads/inline-second.webp)
[/login]

    ![代码](/assets/uploads/inline-example.png)
    ![临时地址示例](blob:example)`
	keys, err := inlineImageKeys(body, true)
	if err != nil || !slices.Equal(keys, []string{"inline-first.png", "inline-second.webp"}) {
		t.Fatalf("got keys %q, error %v", keys, err)
	}
	if keys, err := inlineImageKeys(body, false); err != nil || len(keys) != 0 {
		t.Fatalf("plain text claimed images %q, error %v", keys, err)
	}
	if _, err := inlineImageKeys("![图片](blob:http://localhost/placeholder)", true); !errors.Is(err, errInlineImage) {
		t.Fatalf("unresolved placeholder returned %v", err)
	}
}

func TestImageReplyLength(t *testing.T) {
	const image = "![图片说明](/assets/uploads/inline-shot.png)"
	const hidden = "[login]\n" + image + "\n[/login]"
	if err := checkImageReply(hidden, 200, false); err != nil {
		t.Fatalf("image-only reply failed: %v", err)
	}
	if err := checkImageReply(hidden, 1, true); !errors.Is(err, errImageReplyText) {
		t.Fatalf("image description or visibility label counted as text: %v", err)
	}
	for _, body := range []string{"**好**" + image, "!["} {
		var tooShort *postBodyLengthError
		if err := checkImageReply(body, 3, false); !errors.As(err, &tooShort) {
			t.Errorf("short reply %q returned %v", body, err)
		}
	}
	if err := checkImageReply("看截图"+image, 3, true); err != nil {
		t.Fatalf("captioned image failed: %v", err)
	}
}
