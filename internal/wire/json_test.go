package wire

import "testing"

func TestAmbiguousValues(t *testing.T) {
	for _, bad := range []string{
		`{"base_id":"demo_bp","base_id":"demo_ut"}`,
		`{"bases":[{"user":"a","\u0075ser":"b"}]}`,
		`{"BASE_ID":"demo_bp"}`,
		`{}{}`, `{"bad":1`, `["x",]`, string([]byte{'"', 0xff, '"'}),
	} {
		if Valid([]byte(bad)) {
			t.Error(bad)
		}
	}
	if !Valid([]byte(`{"base_id":"123","info":[true,false,1,null,{"name":"Тест"}]}`)) {
		t.Fatal("valid document rejected")
	}
}
