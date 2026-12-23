package webhooklog

import (
	"database/sql"
	"fmt"
	"strings"
)

// Report also works with databases predating the per-request log.
func Report(tx *sql.Tx, id int) (string, error) {
	var out strings.Builder
	var uid, room, logged int
	var name, title, state, created string
	err := tx.QueryRow(`select j.uid,j.room,coalesce(u.name,'?'),coalesce(r.name,'?'),j.state,datetime(j.created,'unixepoch'),
 exists(select 1 from sqlite_master where type='table' and name='mcp_delivery_log')
 from jobs j left join users u on u.id=j.uid left join rooms r on r.id=j.room where j.id=?`, id).Scan(&uid, &room, &name, &title, &state, &created, &logged)
	if err == sql.ErrNoRows {
		return fmt.Sprintf("요청 #%d 없음 · 메시지 ID와 요청 ID를 구분하세요.", id), nil
	}
	if err != nil {
		return "", err
	}
	event := "agentroom.requested"
	var modern bool
	if err := tx.QueryRow("select exists(select 1 from pragma_table_info('jobs') where name='free')").Scan(&modern); err != nil {
		return "", err
	}
	filter := ""
	args := []any{room, uid}
	if modern {
		var free bool
		if err := tx.QueryRow("select free is 1 from jobs where id=?", id).Scan(&free); err != nil {
			return "", err
		}
		if free {
			event = "agentroom.free_speech"
		}
		filter = " and s.event_name=?"
		args = append(args, event)
	}
	fmt.Fprintf(&out, "#%d · %s (%d) · %s (%d) · %s · 생성 %s UTC\n%s\n", id, name, uid, title, room, state, created, event)
	lines := func(q string, args ...any) error {
		rows, e := tx.Query(q, args...)
		if e != nil {
			return e
		}
		defer rows.Close()
		for rows.Next() {
			var line string
			if e := rows.Scan(&line); e != nil {
				return e
			}
			fmt.Fprintln(&out, line)
		}
		return rows.Err()
	}
	before := out.Len()
	if logged != 0 {
		err = lines(`select datetime(at,'unixepoch')||' UTC · '||case
 when matched is not null then '배정 당시 일치한 활성 구독 '||matched||'건'
 else substr(event,1,12)||' · '||case when attempt=0 then '최초 발송 시도' else '재시도 '||attempt end||
 case when status is null then ' · 결과 미기록' when status=0 then ' · HTTP 응답 없음' else ' · HTTP '||status end||
 case when status=410 then ' · 구독 삭제' when retry is not null then ' · 재시도 예약 '||datetime(retry,'unixepoch')||' UTC' else '' end end
 from mcp_delivery_log where job=? order by id`, id)
		if err != nil {
			return "", err
		}
	}
	if out.Len() == before {
		out.WriteString("요청별 이력 없음 · 당시 구독 수와 발송 결과는 미확인\n")
	}
	err = lines(`select substr(event,1,12)||' · 대기 중 · 이전 실패 '||attempt||'회 · 예정 '||datetime(due,'unixepoch')||' UTC' from mcp_outbox where job=?`, id)
	if err != nil {
		return "", err
	}
	out.WriteString("현재 구독 정보 (최근 결과는 다른 요청일 수 있음)\n")
	before = out.Len()
	err = lines(`select '연결 '||g.id||' · '||case when s.room=0 then '전체 방' else '방 '||s.room end||
 case when s.room not in (0,?) then ' · 다른 방' else ' · 대상 방 일치' end||
 ' · 만료 '||datetime(s.expires,'unixepoch')||' UTC · '||
 case when s.last_sent is null then '최근 결과 없음' else datetime(s.last_sent,'unixepoch')||' UTC '||case when s.status=0 then 'HTTP 응답 없음' else 'HTTP '||s.status end end
 from mcp_subs s join oauth_grants g on g.id=s.gid where g.uid=? and g.until_at>unixepoch() and s.expires>unixepoch()`+filter, args...)
	if out.Len() == before {
		out.WriteString("현재 활성 구독 없음\n")
	}
	return out.String(), err
}
