SELECT concat_ws('/',count(*),sum(id),count(*) FILTER (WHERE category='tech'),
    sum(CASE WHEN category='tech' THEN id ELSE 0 END),
    count(*) FILTER (WHERE title='New post '||(id-2000) AND published AND category='news' AND blog_id=1)),
    current_setting('server_version') FROM posts;
