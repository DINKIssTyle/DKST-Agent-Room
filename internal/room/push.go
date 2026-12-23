package room

import (
	"crypto/ecdh"
	"encoding/base64"
	"log"
	"net/http"
	"net/url"
	"strings"
	"time"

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
		keys["settings"] = t.One("select foreground,label from push_devices join push_info using(device) where uid=? and device=?", uid, device)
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
		if _, ok := in["label"]; ok {
			t.Run("update push_info set label=? where device=?", label, device)
		}
	default:
		store.Require(false, 400, "알림 설정 오류")
	}
	return store.Obj{"ok": true}
}

func queuePush(t store.Tx, room, message int) {
	t.Run(`insert into push_queue(device,uid,message)
 select p.device,p.uid,? from push_devices p join members m on p.uid=m.uid
 join users u on u.id=p.uid where m.room=? and u.active and u.kind='human'
 and (p.foreground=1 or p.viewing<>m.room or p.seen<unixepoch()-15)`, message, room)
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
		t.Run(`delete from push_queue where not exists(select 1 from messages m join members b on b.room=m.room
   where m.id=push_queue.message and b.uid=push_queue.uid and m.created>unixepoch()-300)`)
		return t.All(`select i.id as registration,q.id,q.attempts,q.message,p.device,p.endpoint,p.origin,p.auth,p.dh,k.private,k.public,
   r.id as room,r.name as title,a.name as agent,c.public_url
   from push_queue q join push_devices p on p.device=q.device and p.uid=q.uid
   join push_info i on i.device=p.device join messages m on m.id=q.message join users a on a.id=m.uid join rooms r on r.id=m.room
   cross join push_keys k cross join config c where q.due<=unixepoch() order by q.id limit 16`)
	}).([]store.Obj)
	for _, v := range items {
		select {
		case <-s.done:
			return
		default:
		}
		if !ValidPushEndpoint(v.Str("endpoint")) {
			continue
		}
		var live int
		if s.db.QueryRow(`select 1 from push_queue q join members m on m.uid=q.uid where q.id=? and m.room=?`, v.Num("id"), v.Num("room")).Scan(&live) != nil {
			continue
		}
		sub := webpush.Subscription{Endpoint: v.Str("endpoint"), Keys: webpush.Keys{Auth: v.Str("auth"), P256dh: v.Str("dh")}}
		contact := v.Str("public_url")
		if contact == "" {
			contact = v.Str("origin")
		}
		payload := store.Obj{"room": v.Num("room"), "message": v.Num("message"), "title": v.Str("title"), "agent": v.Str("agent")}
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
