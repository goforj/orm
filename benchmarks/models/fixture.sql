CREATE TABLE blogs (id INTEGER PRIMARY KEY, name TEXT NOT NULL);
INSERT INTO blogs WITH RECURSIVE blogs_seed(i) AS (SELECT 1 UNION ALL SELECT i+1 FROM blogs_seed WHERE i<100)
SELECT i,'Blog '||i FROM blogs_seed;
CREATE TABLE posts (
    id INTEGER PRIMARY KEY,
    title TEXT NOT NULL UNIQUE,
    published BOOLEAN NOT NULL,
    category TEXT NOT NULL,
    blog_id INTEGER NOT NULL
);
CREATE INDEX posts_blog ON posts(blog_id);
CREATE TABLE comments (id INTEGER PRIMARY KEY, post_id INTEGER NOT NULL, body TEXT NOT NULL);
CREATE INDEX comments_post ON comments(post_id);
WITH RECURSIVE ids(i) AS (SELECT 1 UNION ALL SELECT i+1 FROM ids WHERE i<2000)
INSERT INTO posts SELECT i,'Post '||i,i%2,'news',(i-1)/20+1 FROM ids;
INSERT INTO comments SELECT id*2-1,id,'First!' FROM posts;
INSERT INTO comments SELECT id*2,id,'Thanks!' FROM posts;
