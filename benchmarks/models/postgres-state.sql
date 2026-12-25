SELECT concat_ws('/',count(*),sum(id),count(*) FILTER (WHERE last_status='down'),
    sum(CASE WHEN last_status='down' THEN id ELSE 0 END),
    count(*) FILTER (WHERE name='new-'||(id-2000) AND enabled AND last_status='up' AND owner_id IS NULL)),
    current_setting('server_version') FROM monitors;
