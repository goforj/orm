SELECT CONCAT_WS('/',COUNT(*),SUM(id),SUM(category='tech'),
    SUM(CASE WHEN category='tech' THEN id ELSE 0 END),
    SUM(title=CONCAT('New post ',id-2000) AND published AND category='news' AND blog_id=1)),
    VERSION() FROM posts;
