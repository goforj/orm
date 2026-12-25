CREATE TABLE blogs (id BIGINT PRIMARY KEY, name TEXT NOT NULL) ENGINE=InnoDB;
INSERT INTO blogs
WITH RECURSIVE ids(i) AS (SELECT 1 UNION ALL SELECT i+1 FROM ids WHERE i<100)
SELECT i, CONCAT('Blog ',i) FROM ids;
CREATE TABLE posts (
    id BIGINT AUTO_INCREMENT PRIMARY KEY,
    title VARCHAR(255) NOT NULL UNIQUE,
    published BOOLEAN NOT NULL,
    category TEXT NOT NULL,
    blog_id BIGINT NOT NULL,
    INDEX posts_blog (blog_id)
) ENGINE=InnoDB;
CREATE TABLE comments (
    id BIGINT PRIMARY KEY,
    post_id BIGINT NOT NULL,
    body TEXT NOT NULL,
    INDEX comments_post (post_id)
) ENGINE=InnoDB;
INSERT INTO posts(id,title,published,category,blog_id)
SELECT i, CONCAT('Post ',i), i%2=1, 'news', (i-1) DIV 20+1
FROM (SELECT (a.id-1)*100+b.id AS i FROM blogs a CROSS JOIN blogs b WHERE a.id<=20) ids
ORDER BY i;
INSERT INTO comments SELECT id*2-1,id,'First!' FROM posts;
INSERT INTO comments SELECT id*2,id,'Thanks!' FROM posts;
ANALYZE TABLE blogs, posts, comments;
