SELECT printf('%d/%d/%d/%d/%d',count(*),sum(id),sum(category='tech'),
    sum(CASE WHEN category='tech' THEN id ELSE 0 END),
    sum(title='New post '||(id-2000) AND published AND category='news' AND blog_id=1)),
    sqlite_source_id() FROM posts;
