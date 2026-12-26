PRAGMA journal_mode=WAL;
PRAGMA busy_timeout=5000;
CREATE TABLE IF NOT EXISTS config(addr TEXT,cert TEXT,keyfile TEXT);
INSERT INTO config(addr,cert,keyfile) SELECT '127.0.0.1:8787','','' WHERE NOT EXISTS(SELECT 1 FROM config);
CREATE TABLE IF NOT EXISTS users(id INTEGER PRIMARY KEY,name TEXT UNIQUE COLLATE NOCASE,kind TEXT,hash TEXT UNIQUE,voice TEXT,url TEXT,secret TEXT,model TEXT,prompt TEXT,history INTEGER,budget INTEGER,vision INTEGER,active INTEGER,leader INTEGER NOT NULL DEFAULT 0,log_access INTEGER NOT NULL DEFAULT 0);
CREATE TABLE IF NOT EXISTS key_copies(uid INTEGER PRIMARY KEY, sealed BLOB NOT NULL);
CREATE TABLE IF NOT EXISTS rooms(id INTEGER PRIMARY KEY,name TEXT);
INSERT OR IGNORE INTO rooms VALUES(1,'라운지');
CREATE TABLE IF NOT EXISTS members(room INTEGER,uid INTEGER,PRIMARY KEY(room,uid));
CREATE TABLE IF NOT EXISTS messages(id INTEGER PRIMARY KEY,room INTEGER,uid INTEGER,text TEXT,image INTEGER,created INTEGER DEFAULT(unixepoch()),discussion INTEGER);
CREATE INDEX IF NOT EXISTS timeline ON messages(room,id);
CREATE TABLE IF NOT EXISTS images(id INTEGER PRIMARY KEY,room INTEGER,uid INTEGER,data TEXT);
CREATE TABLE IF NOT EXISTS boards(id INTEGER PRIMARY KEY,room INTEGER,name TEXT,human INTEGER,agent INTEGER,notice INTEGER NOT NULL DEFAULT 0);
CREATE TABLE IF NOT EXISTS posts(id INTEGER PRIMARY KEY,board INTEGER,uid INTEGER,title TEXT,text TEXT,created INTEGER DEFAULT(unixepoch()));
CREATE TABLE IF NOT EXISTS discussions(id INTEGER PRIMARY KEY,room INTEGER,topic TEXT,agents TEXT,cap INTEGER,count INTEGER DEFAULT 0,active INTEGER DEFAULT 1,waiting INTEGER NOT NULL DEFAULT 0);
CREATE TABLE IF NOT EXISTS jobs(id INTEGER PRIMARY KEY,room INTEGER,uid INTEGER,message INTEGER,discussion INTEGER,state TEXT DEFAULT 'pending',created INTEGER DEFAULT(unixepoch()),error TEXT DEFAULT '',fetched_at INTEGER,failed_at INTEGER);
CREATE INDEX IF NOT EXISTS queue ON jobs(state,uid);
UPDATE jobs SET state='pending' WHERE state='sending';
CREATE TABLE IF NOT EXISTS push_keys(id INTEGER PRIMARY KEY,private TEXT,public TEXT);
CREATE TABLE IF NOT EXISTS push_devices(device TEXT PRIMARY KEY,uid INTEGER,endpoint TEXT UNIQUE,origin TEXT,auth TEXT,dh TEXT,foreground INTEGER,viewing INTEGER DEFAULT 0,seen INTEGER DEFAULT 0);
CREATE TABLE IF NOT EXISTS push_queue(id INTEGER PRIMARY KEY AUTOINCREMENT,device TEXT,uid INTEGER,message INTEGER,post INTEGER,attempts INTEGER DEFAULT 0,due INTEGER DEFAULT(unixepoch()));
CREATE TABLE IF NOT EXISTS push_options(
  device TEXT PRIMARY KEY, chat INTEGER NOT NULL DEFAULT 1, board_mode TEXT NOT NULL DEFAULT 'off',
  board_ids TEXT NOT NULL DEFAULT '[]', start_time TEXT NOT NULL DEFAULT '',
  end_time TEXT NOT NULL DEFAULT '', zone TEXT NOT NULL DEFAULT ''
);
INSERT OR IGNORE INTO push_options(device) SELECT device FROM push_devices;
CREATE TRIGGER IF NOT EXISTS push_options_added AFTER INSERT ON push_devices
BEGIN INSERT INTO push_options(device) VALUES(new.device); END;
CREATE TRIGGER IF NOT EXISTS push_options_removed AFTER DELETE ON push_devices
BEGIN DELETE FROM push_options WHERE device=old.device; END;
CREATE TRIGGER IF NOT EXISTS push_reset AFTER UPDATE OF hash,kind,active ON users
WHEN old.hash IS NOT new.hash OR new.kind!='human' OR new.active=0
BEGIN DELETE FROM push_devices WHERE uid=old.id; END;
CREATE TRIGGER IF NOT EXISTS push_cleanup AFTER DELETE ON push_devices
BEGIN DELETE FROM push_queue WHERE device=old.device; END;
CREATE TABLE IF NOT EXISTS avatars(uid INTEGER PRIMARY KEY,version TEXT UNIQUE NOT NULL,data TEXT NOT NULL);
CREATE TABLE IF NOT EXISTS push_info(id INTEGER PRIMARY KEY AUTOINCREMENT,device TEXT UNIQUE NOT NULL,label TEXT DEFAULT '',registered INTEGER,last_attempt INTEGER,status INTEGER);
INSERT INTO push_info(device) SELECT device FROM push_devices WHERE device NOT IN (SELECT device FROM push_info);
CREATE TRIGGER IF NOT EXISTS push_info_added AFTER INSERT ON push_devices
BEGIN INSERT INTO push_info(device,registered) VALUES(new.device,unixepoch()); END;
CREATE TRIGGER IF NOT EXISTS push_info_removed AFTER DELETE ON push_devices
BEGIN DELETE FROM push_info WHERE device=old.device; END;

CREATE TABLE IF NOT EXISTS mcp_config(id INTEGER PRIMARY KEY,base TEXT NOT NULL DEFAULT '',redirect TEXT NOT NULL DEFAULT 'https://chatgpt.com/connector_platform_oauth_redirect');
INSERT OR IGNORE INTO mcp_config(id) VALUES(1);
CREATE TABLE IF NOT EXISTS oauth_clients(id TEXT PRIMARY KEY,method TEXT,secret TEXT,created INTEGER DEFAULT(unixepoch()));
CREATE TABLE IF NOT EXISTS oauth_codes(hash TEXT PRIMARY KEY,uid INTEGER,client TEXT,challenge TEXT,resource TEXT,expires INTEGER);
CREATE TABLE IF NOT EXISTS oauth_grants(id INTEGER PRIMARY KEY AUTOINCREMENT,uid INTEGER,client TEXT,resource TEXT,access TEXT UNIQUE,refresh TEXT UNIQUE,expires INTEGER,until_at INTEGER,created INTEGER DEFAULT(unixepoch()),last_used INTEGER);
CREATE TABLE IF NOT EXISTS oauth_used(hash TEXT PRIMARY KEY,gid INTEGER);
CREATE TABLE IF NOT EXISTS mcp_subs(id TEXT PRIMARY KEY,gid INTEGER,room INTEGER,callback TEXT,secret BLOB,previous BLOB,rotate_until INTEGER,verified INTEGER,expires INTEGER,last_sent INTEGER,status INTEGER);
CREATE TABLE IF NOT EXISTS mcp_outbox(id INTEGER PRIMARY KEY AUTOINCREMENT,sub TEXT,job INTEGER,event TEXT UNIQUE,attempt INTEGER DEFAULT 0,due INTEGER DEFAULT(unixepoch()),UNIQUE(sub,job));
CREATE TABLE IF NOT EXISTS mcp_writes(uid INTEGER,nonce TEXT,body TEXT,post INTEGER,PRIMARY KEY(uid,nonce));
CREATE TRIGGER IF NOT EXISTS mcp_revoke AFTER UPDATE OF hash,kind,active ON users
WHEN old.hash IS NOT new.hash OR old.kind<>new.kind OR new.active=0
BEGIN
 DELETE FROM oauth_grants WHERE uid=old.id;
 DELETE FROM oauth_codes WHERE uid=old.id;
END;
CREATE TRIGGER IF NOT EXISTS oauth_cleanup AFTER DELETE ON oauth_grants BEGIN
 DELETE FROM oauth_used WHERE gid=old.id;
 DELETE FROM mcp_subs WHERE gid=old.id;
END;
CREATE TRIGGER IF NOT EXISTS sub_cleanup AFTER DELETE ON mcp_subs BEGIN
 DELETE FROM mcp_outbox WHERE sub=old.id;
END;

CREATE TABLE IF NOT EXISTS oauth_manual(client TEXT PRIMARY KEY,redirect TEXT NOT NULL);
CREATE TRIGGER IF NOT EXISTS oauth_client_cleanup AFTER DELETE ON oauth_clients BEGIN
 DELETE FROM oauth_manual WHERE client=old.id;
 DELETE FROM oauth_codes WHERE client=old.id;
 DELETE FROM oauth_grants WHERE client=old.id;
END;

-- A private grant scopes the tunnel to one agent and owns its event subscriptions.
CREATE TABLE IF NOT EXISTS room_tunnel(id INTEGER PRIMARY KEY CHECK(id=1), tunnel TEXT, executable TEXT, uid INTEGER, sealed BLOB, gid INTEGER);
CREATE TRIGGER IF NOT EXISTS room_tunnel_revoked AFTER DELETE ON oauth_grants
WHEN old.client='room-tunnel' BEGIN
 UPDATE room_tunnel SET gid=NULL WHERE gid=old.id;
END;

-- Independent of subscriptions so a 410 does not erase delivery evidence.
CREATE TABLE IF NOT EXISTS mcp_delivery_log(
 id INTEGER PRIMARY KEY, job INTEGER NOT NULL, at INTEGER NOT NULL DEFAULT(unixepoch()),
 matched INTEGER, event TEXT, attempt INTEGER, status INTEGER, retry INTEGER
);
CREATE INDEX IF NOT EXISTS mcp_delivery_job ON mcp_delivery_log(job,id);
CREATE INDEX IF NOT EXISTS mcp_delivery_time ON mcp_delivery_log(at);

-- The selected guide survives restarts. Observations belong to one key or grant.
CREATE TABLE IF NOT EXISTS participant_setup(uid INTEGER PRIMARY KEY, app TEXT NOT NULL, contacted INTEGER DEFAULT 0, replied INTEGER DEFAULT 0);
CREATE TABLE IF NOT EXISTS grant_activity(gid INTEGER PRIMARY KEY, replied INTEGER DEFAULT 0);
CREATE TRIGGER IF NOT EXISTS setup_reset AFTER UPDATE OF hash,kind ON users BEGIN
 DELETE FROM participant_setup WHERE uid=new.id AND old.kind<>new.kind;
 UPDATE participant_setup SET contacted=0,replied=0 WHERE uid=new.id AND old.hash IS NOT new.hash;
END;
CREATE TRIGGER IF NOT EXISTS activity_cleanup AFTER DELETE ON oauth_grants BEGIN
 DELETE FROM grant_activity WHERE gid=old.id;
END;

-- One shared balance per participant, including when they belong to several rooms.
CREATE TABLE IF NOT EXISTS free_speech(
 uid INTEGER PRIMARY KEY, rate INTEGER NOT NULL CHECK(rate BETWEEN 1 AND 60),
 anchor INTEGER NOT NULL, slot INTEGER NOT NULL, credit INTEGER NOT NULL CHECK(credit IN (0,1)),
 due INTEGER NOT NULL
);

CREATE TABLE IF NOT EXISTS comments(
 id INTEGER PRIMARY KEY AUTOINCREMENT, post INTEGER NOT NULL, parent INTEGER NOT NULL DEFAULT 0,
 uid INTEGER NOT NULL, text TEXT NOT NULL, created INTEGER NOT NULL DEFAULT(unixepoch()),
 edited INTEGER, deleted INTEGER NOT NULL DEFAULT 0, revision INTEGER NOT NULL DEFAULT 1
);
CREATE INDEX IF NOT EXISTS post_comments ON comments(post,id);
CREATE TABLE IF NOT EXISTS comment_notices(
 id INTEGER PRIMARY KEY AUTOINCREMENT, recipient INTEGER NOT NULL, comment INTEGER NOT NULL,
 attempt INTEGER DEFAULT 0, due INTEGER DEFAULT(unixepoch()), UNIQUE(recipient,comment)
);
CREATE INDEX IF NOT EXISTS notice_comment ON comment_notices(comment);
CREATE TRIGGER IF NOT EXISTS remove_comment_events AFTER DELETE ON comment_notices
BEGIN DELETE FROM mcp_outbox WHERE job=-old.id AND sub IN (SELECT id FROM mcp_subs WHERE event_name='agentroom.comment'); END;
CREATE TRIGGER IF NOT EXISTS remove_comment_notices AFTER DELETE ON comments
BEGIN DELETE FROM comment_notices WHERE comment=old.id; END;
CREATE TABLE IF NOT EXISTS post_notices(
 id INTEGER PRIMARY KEY AUTOINCREMENT, recipient INTEGER NOT NULL, post INTEGER NOT NULL,
 revision INTEGER NOT NULL DEFAULT 1, attempt INTEGER DEFAULT 0, due INTEGER DEFAULT(unixepoch()),
 UNIQUE(recipient,post,revision)
);
CREATE INDEX IF NOT EXISTS post_notice_post ON post_notices(post);
CREATE INDEX IF NOT EXISTS webhook_post_notice_due ON post_notices(due,id) WHERE due IS NOT NULL AND attempt<6;
CREATE INDEX IF NOT EXISTS recipient_post_notices ON post_notices(recipient,id);
CREATE TRIGGER IF NOT EXISTS remove_post_events AFTER DELETE ON post_notices
BEGIN DELETE FROM mcp_outbox WHERE job=-old.id AND sub IN (SELECT id FROM mcp_subs WHERE event_name='agentroom.post'); END;
CREATE TRIGGER IF NOT EXISTS remove_post_notices AFTER DELETE ON posts
BEGIN DELETE FROM post_notices WHERE post=old.id; END;
CREATE TABLE IF NOT EXISTS retention(
 id INTEGER PRIMARY KEY CHECK(id=1), chat INTEGER DEFAULT 0, images INTEGER DEFAULT 0,
 boards INTEGER DEFAULT 0, logs INTEGER DEFAULT 0, last_run INTEGER DEFAULT 0
);
INSERT OR IGNORE INTO retention(id) VALUES(1);
CREATE TABLE IF NOT EXISTS retained_ids(name TEXT PRIMARY KEY, high INTEGER NOT NULL);
CREATE INDEX IF NOT EXISTS message_images ON messages(image,created) WHERE image>0;
CREATE INDEX IF NOT EXISTS job_message ON jobs(message);
CREATE INDEX IF NOT EXISTS post_board ON posts(board,id);
CREATE INDEX IF NOT EXISTS webhook_notice_due ON comment_notices(due,id) WHERE due IS NOT NULL AND attempt<6;
CREATE INDEX IF NOT EXISTS recipient_notices ON comment_notices(recipient,id);
CREATE INDEX IF NOT EXISTS comment_parent ON comments(parent) WHERE parent>0;
CREATE TABLE IF NOT EXISTS message_reactions(
 message INTEGER NOT NULL, uid INTEGER NOT NULL,
 reaction TEXT NOT NULL CHECK(reaction IN ('like','dislike')),
 updated INTEGER NOT NULL DEFAULT(unixepoch()),
 PRIMARY KEY(message,uid)
);
CREATE INDEX IF NOT EXISTS reaction_message ON message_reactions(message);
CREATE TABLE IF NOT EXISTS agent_reads(
 room INTEGER NOT NULL, uid INTEGER NOT NULL,
 last_msg INTEGER NOT NULL DEFAULT 0,
 PRIMARY KEY(room,uid)
);
CREATE TABLE IF NOT EXISTS log_access_audit(
 id INTEGER PRIMARY KEY AUTOINCREMENT,
 at INTEGER NOT NULL DEFAULT(unixepoch()),
 uid INTEGER NOT NULL,
 name TEXT NOT NULL,
 kind TEXT NOT NULL,
 section TEXT NOT NULL DEFAULT 'all',
 lim INTEGER NOT NULL DEFAULT 20,
 job INTEGER NOT NULL DEFAULT 0
);
CREATE INDEX IF NOT EXISTS log_access_audit_time ON log_access_audit(at);
