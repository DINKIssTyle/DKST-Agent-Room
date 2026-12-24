package room

import (
	"crypto/ecdh"
	"encoding/base64"
	"log"
	"net/http"
	"net/url"
	"strings"
	"time"
	_ "time/tzdata"

	webpush "github.com/SherClockHolmes/webpush-go"

	"dkst/room/internal/store"
)

func ValidPushEndpoint(raw string) bool {
	u, err := url.Parse(raw)
	if err != nil || len(raw) > 4096 || u.Scheme != "https" || u.User != nil || u.Port() != "" || u.Fragment != "" || len(u.Path) < 2 {
		return false
	}
	host := u.Hostname()
	return host == "fcm.googleapis.com" || host == "updates.push.services.mozilla.com" || host == "web.push.apple.com" || strings.HasSuffix(host, ".notify.windows.com")
}

func pushSettings(t store.Tx, uid int, in store.Obj) any {
	device := in.Str("device")
	store.Require(len(device) >= 32 && len(device) <= 64, 400, "알림 기기 식별 오류")
	switch in.Str("action") {
	case "status":
		keys := t.One("select public from push_keys where id=1")
		if keys == nil {
			private, public, err := webpush.GenerateVAPIDKeys()
			store.Must(err)
			t.Run("insert into push_keys values(1,?,?)", private, public)
			keys = store.Obj{"public": public}
		}
		keys["settings"] = t.One("select foreground,label,chat,board_mode,board_ids,start_time,end_time,zone from push_devices join push_info using(device) join push_options using(device) where uid=? and device=?", uid, device)
		return keys
	case "off":
		t.Run("delete from push_devices where uid=? and device=?", uid, device)
	case "view":
		t.Run("update push_devices set viewing=?,seen=unixepoch() where uid=? and device=? and foreground=0", in.Num("room"), uid, device)
	case "on":
		origin, parseErr := url.Parse(in.Str("origin"))
		store.Require(parseErr == nil && origin.Scheme == "https" && origin.Hostname() != "" && origin.User == nil && origin.Path == "" && origin.RawQuery == "" && origin.Fragment == "", 400, "HTTPS 주소에서 알림을 켜 주세요.")
		endpoint := in.Str("endpoint")
		auth, e := base64.RawURLEncoding.DecodeString(in.Str("auth"))
		dh, err := base64.RawURLEncoding.DecodeString(in.Str("p256dh"))
		_, keyErr := ecdh.P256().NewPublicKey(dh)
		store.Require(ValidPushEndpoint(endpoint) && e == nil && len(auth) == 16 && err == nil && keyErr == nil, 400, "지원하지 않는 푸시 서비스 또는 잘못된 구독 정보입니다.")
		store.Require(t.One("select id from push_keys where id=1") != nil, 400, "알림 설정을 다시 열어주세요")
		label := strings.TrimSpace(in.Str("label"))
		store.Require(len([]rune(label)) <= 48, 400, "기기 이름은 48자까지 입력하세요.")
		if t.One("select device from push_devices where device=? and uid=? and endpoint=?", device, uid, endpoint) != nil {
			t.Run("update push_devices set auth=?,dh=?,foreground=?,viewing=0,seen=0 where device=?", in.Str("auth"), in.Str("p256dh"), in.Flag("foreground"), device)
		} else {
			t.Run("delete from push_devices where device=? or endpoint=?", device, endpoint)
			store.Require(t.One("select count(*) as n from push_devices where uid=?", uid).Num("n") < 20, 400, "계정당 알림 기기는 최대 20개입니다.")
			t.Run("insert into push_devices(device,uid,endpoint,origin,auth,dh,foreground) values(?,?,?,?,?,?,?)", device, uid, endpoint, origin.String(), in.Str("auth"), in.Str("p256dh"), in.Flag("foreground"))
		}
		savePushOptions(t, uid, device, in)
		if _, ok := in["label"]; ok {
			t.Run("update push_info set label=? where device=?", label, device)
		}
	default:
		store.Require(false, 400, "알림 설정 오류")
	}
	return store.Obj{"ok": true}
}

func savePushOptions(t store.Tx, uid int, device string, in store.Obj) {
	mode := in.Str("board_mode")
	// Earlier clients only configure chat.
	if mode == "" {
		return
	}
	chat := in.Flag("chat")
	store.Require(mode == "off" || mode == "all" || mode == "selected", 400, "게시판 알림 설정 오류")
	store.Require(chat || mode != "off", 400, "알림 종류를 선택하세요.")
	ids := []int{}
	if mode == "selected" {
		ids = store.IDs(in["board_ids"])
		count := t.One(`select count(*) as n from boards where id in (select value from json_each(?))
     and (human & 1)=1 and (room=0 or room in (select room from members where uid=?))`, store.Pack(ids), uid)
		store.Require(len(ids) > 0 && count.Num("n") == len(ids), 400, "읽을 수 있는 게시판을 선택하세요.")
	}
	start, end, zone := in.Str("start_time"), in.Str("end_time"), in.Str("zone")
	if start != "" || end != "" {
		_, a := time.Parse("15:04", start)
		_, b := time.Parse("15:04", end)
		store.Require(a == nil && b == nil && len(start) == 5 && len(end) == 5 && start != end, 400, "시작과 종료 시각을 다르게 지정하세요.")
		_, err := time.LoadLocation(zone)
		store.Require(zone != "" && zone != "Local" && err == nil, 400, "기기 시간대를 확인하세요.")
	} else {
		zone = ""
	}
	t.Run("update push_options set chat=?,board_mode=?,board_ids=?,start_time=?,end_time=?,zone=? where device=?", chat, mode, store.Pack(ids), start, end, zone, device)
}

// A window includes its first minute and excludes its last. Empty means all day.
func pushAllowed(o store.Obj, now time.Time) bool {
	start, end := o.Str("start_time"), o.Str("end_time")
	if start == "" {
		return true
	}
	loc, err := time.LoadLocation(o.Str("zone"))
	if err != nil {
		return false
	}
	clock := now.In(loc).Format("15:04")
	if start > end {
		return clock >= start || clock < end
	}
	return clock >= start && clock < end
}

const boardEligible = `(b.human & 1)=1 and (b.room=0 or exists(select 1 from members m where m.room=b.room and m.uid=p.uid))
 and (o.board_mode='all' or (o.board_mode='selected' and b.id in (select value from json_each(o.board_ids))))`

func queuePush(t store.Tx, room, message int) {
	devices := t.All(`select p.device,p.uid,o.start_time,o.end_time,o.zone from push_devices p join push_options o using(device)
 join members m on p.uid=m.uid where m.room=? and o.chat
 and (p.foreground=1 or p.viewing<>m.room or p.seen<unixepoch()-15)`, room)
	enqueueDevices(t, devices, message, nil)
}

func queuePost(t store.Tx, board, post int) {
	devices := t.All(`select p.device,p.uid,o.start_time,o.end_time,o.zone from push_devices p join push_options o using(device)
 join boards b on b.id=? where `+boardEligible, board)
	enqueueDevices(t, devices, nil, post)
}

func enqueueDevices(t store.Tx, devices []store.Obj, message, post any) {
	now := time.Now()
	for _, d := range devices {
		if pushAllowed(d, now) {
			t.Run("insert into push_queue(device,uid,message,post) values(?,?,?,?)", d.Str("device"), d.Num("uid"), message, post)
		}
	}
}

// Check current permissions and preferences immediately before each attempt.
func pendingPush(t store.Tx, id int) store.Obj {
	v := t.One(`select i.id as registration,q.id,q.attempts,q.message,q.post,p.device,p.endpoint,p.origin,p.auth,p.dh,k.private,k.public,
 o.start_time,o.end_time,o.zone,coalesce(b.room,r.id) as room,coalesce(b.name,r.name) as title,
 b.id as board,a.name as agent,c.public_url
 from push_queue q join push_devices p on p.device=q.device and p.uid=q.uid
 join push_info i on i.device=p.device join push_options o on o.device=p.device
 join users u on u.id=p.uid and u.active and u.kind='human'
 left join messages m on m.id=q.message left join rooms r on r.id=m.room
 left join posts x on x.id=q.post left join boards b on b.id=x.board
 join users a on a.id=coalesce(m.uid,x.uid)
 cross join push_keys k cross join config c where q.id=? and (
 (o.chat and m.created>unixepoch()-300 and exists(select 1 from members where uid=p.uid and room=r.id))
 or (x.created>unixepoch()-300 and `+boardEligible+`))`, id)
	if v == nil || !pushAllowed(v, time.Now()) || !ValidPushEndpoint(v.Str("endpoint")) {
		t.Run("delete from push_queue where id=?", id)
		return nil
	}
	return v
}

var pushClient = &http.Client{Timeout: 10 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}

func (s *Service) PushLoop() {
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-s.done:
			return
		case <-ticker.C:
			s.SendPending(pushClient)
		}
	}
}

func (s *Service) SendPending(client webpush.HTTPClient) {
	defer func() {
		if recover() != nil {
			log.Print("푸시 대기열 처리 실패")
		}
	}()
	items := store.Transaction(s.db, func(t store.Tx) any {
		return t.All("select id from push_queue where due<=unixepoch() order by id limit 16")
	}).([]store.Obj)
	for _, item := range items {
		select {
		case <-s.done:
			return
		default:
		}
		v := store.Transaction(s.db, func(t store.Tx) any { return pendingPush(t, item.Num("id")) }).(store.Obj)
		if v == nil {
			continue
		}
		sub := webpush.Subscription{Endpoint: v.Str("endpoint"), Keys: webpush.Keys{Auth: v.Str("auth"), P256dh: v.Str("dh")}}
		contact := v.Str("public_url")
		if contact == "" {
			contact = v.Str("origin")
		}
		payload := store.Obj{"room": v.Num("room"), "message": v.Num("message"), "title": v.Str("title"), "agent": v.Str("agent")}
		if v.Num("post") > 0 {
			payload = store.Obj{"title": v.Str("title"), "board": v.Num("board"), "post": v.Num("post"), "room": v.Num("room")}
		}
		if v.Str("start_time") != "" {
			payload["start_time"], payload["end_time"], payload["zone"] = v.Str("start_time"), v.Str("end_time"), v.Str("zone")
		}
		res, err := webpush.SendNotification([]byte(store.Pack(payload)), &sub, &webpush.Options{HTTPClient: client, Subscriber: contact, VAPIDPrivateKey: v.Str("private"), VAPIDPublicKey: v.Str("public"), TTL: 300})
		status := 0
		if err == nil {
			status = res.StatusCode
			res.Body.Close()
		}
		store.Transaction(s.db, func(t store.Tx) any {
			if t.One("select id from push_info where id=?", v.Num("registration")) == nil {
				return nil
			}
			t.Run("update push_info set last_attempt=unixepoch(),status=? where id=?", status, v.Num("registration"))
			switch {
			case status == 404 || status == 410:
				t.Run("delete from push_devices where device=? and endpoint=?", v.Str("device"), v.Str("endpoint"))
			case (status == 0 || status == 429 || status >= 500) && v.Num("attempts") < 2:
				t.Run("update push_queue set attempts=attempts+1,due=unixepoch()+15*(attempts+1) where id=?", v.Num("id"))
			default:
				if status < 200 || status >= 300 {
					log.Printf("푸시 전송 실패 (HTTP %d)", status)
				}
				t.Run("delete from push_queue where id=?", v.Num("id"))
			}
			return nil
		})
	}
}
