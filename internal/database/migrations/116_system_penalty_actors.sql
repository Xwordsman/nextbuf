-- PHP recorded automatic penalties with actor UID zero.
ALTER TABLE member_penalties ALTER COLUMN actor_id DROP NOT NULL;
