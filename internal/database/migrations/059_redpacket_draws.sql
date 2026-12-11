CREATE INDEX post_enhancements_packet_draw_idx ON post_enhancements (deadline, topic_id)
    WHERE kind = 'redpacket' AND status = 'open' AND config->>'Entry' = 'draw';
