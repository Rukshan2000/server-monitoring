-- Latest security and database report of each server.
ALTER TABLE servers ADD COLUMN health jsonb;
