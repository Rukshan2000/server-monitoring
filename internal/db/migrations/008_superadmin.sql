-- superadmin: everything an admin can do, plus API keys and the hidden service accounts (such as the MCP user).
INSERT INTO roles VALUES ('superadmin');
INSERT INTO permissions VALUES ('apikeys.manage');
INSERT INTO role_permissions SELECT 'superadmin', permission FROM role_permissions WHERE role = 'admin';
INSERT INTO role_permissions VALUES ('superadmin', 'apikeys.manage');
ALTER TABLE users ADD COLUMN hidden boolean NOT NULL DEFAULT false;
UPDATE users SET hidden = true WHERE email = 'claude-mcp@monitor.local';
