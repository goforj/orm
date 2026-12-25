<?php

declare(strict_types=1);

require __DIR__.'/vendor/autoload.php';

use Illuminate\Database\Capsule\Manager;
use Illuminate\Database\Eloquent\Model;
use Illuminate\Database\Eloquent\Relations\HasMany;

final class Blog extends Model
{
    public $timestamps = false;

    public function posts(): HasMany
    {
        return $this->hasMany(Post::class);
    }
}

final class Post extends Model
{
    public $timestamps = false;
    protected $guarded = [];

    public function comments(): HasMany
    {
        return $this->hasMany(Comment::class);
    }
}

final class Comment extends Model
{
    public $timestamps = false;
}

function operation(string $op, int $id, bool $verify = false): int
{
    switch ($op) {
        case 'find':
            return Post::findOrFail($id)->id;
        case 'nested':
            $blog = Blog::with('posts.comments')->findOrFail(($id - 1) % 100 + 1);
            if ($verify && ($blog->id !== 1 || $blog->name !== 'Blog 1' || !$blog->relationLoaded('posts'))) {
                throw new RuntimeException('Unexpected blog');
            }
            $rows = $blog->posts;
            break;
        case 'list':
        case 'related':
            $query = Post::where('published', true)->where('id', '>=', $id)->orderBy('id')->limit(20);
            if ($op === 'related') {
                $query->with('comments');
            }
            $rows = $query->get();
            break;
        case 'count':
            return Post::where('published', true)->count();
        case 'insert':
            return Post::create([
                'title' => 'New post '.$id,
                'published' => true,
                'category' => 'news',
                'blog_id' => 1,
            ])->id;
        case 'update':
            return Post::whereKey($id)->update(['category' => 'tech']);
        case 'delete':
            return Post::whereKey($id)->delete();
        default:
            throw new InvalidArgumentException($op);
    }
    if ($verify) {
        if ($rows->count() !== 20) {
            throw new RuntimeException('Incomplete page');
        }
        $page = $op === 'nested' ? $rows->sortBy('id')->values() : $rows;
        foreach ($page as $i => $row) {
            $key = $op === 'nested' ? $i + 1 : 2 * $i + 1;
            if ($row->id !== $key || $row->title !== 'Post '.$key || (bool) $row->published !== ($key % 2 === 1) ||
                $row->category !== 'news' || $row->blog_id !== intdiv($key-1, 20)+1 ||
                $row->relationLoaded('comments') !== ($op !== 'list')) {
                throw new RuntimeException('Unexpected post');
            }
            if ($op !== 'list' && ($row->comments->count() !== 2 ||
                $row->comments->pluck('post_id')->all() !== [$key, $key] ||
                $row->comments->sortBy('id')->pluck('body', 'id')->all() !== [2*$key-1 => 'First!', 2*$key => 'Thanks!'])) {
                throw new RuntimeException('Unexpected comments');
            }
        }
    }
    if ($op === 'nested') {
        return $blog->id + $rows->count() + $rows[0]->comments->count();
    }
    return $rows[19]->id + ($op === 'related' ? $rows[19]->comments->count() : 0);
}

$capsule = new Manager();
$pg = getenv('MODEL_ENGINE') === 'postgres';
$capsule->addConnection($pg
    ? ['driver' => 'pgsql', 'host' => '127.0.0.1', 'database' => 'postgres', 'username' => 'postgres', 'sslmode' => 'disable']
    : ['driver' => 'sqlite', 'database' => ':memory:']);
$capsule->bootEloquent();
$pdo = $capsule->getConnection()->getPdo();
$fixture = file_get_contents(__DIR__.($pg ? '/postgres.sql' : '/fixture.sql'));
$n = (int) $argv[1];
$out = [];
foreach (array_slice($argv, 2) as $op) {
    $pdo->exec($fixture);
    for ($id = 1; $id <= 32; $id++) {
        operation($op, $id, $id === 1);
    }
    $pdo->exec('DROP TABLE comments; DROP TABLE posts; DROP TABLE blogs;'.$fixture);
    $sum = 0;
    $start = hrtime(true);
    for ($id = 1; $id <= $n; $id++) {
        $sum += operation($op, $id);
    }
    $ns = hrtime(true) - $start;
    [$state, $engine] = $pdo->query(file_get_contents(__DIR__.($pg ? '/postgres-state.sql' : '/state.sql')))->fetch(PDO::FETCH_NUM);
    $out[$op] = compact('ns', 'sum', 'state', 'engine');
    $pdo->exec('DROP TABLE comments; DROP TABLE posts; DROP TABLE blogs');
}
echo json_encode($out, JSON_THROW_ON_ERROR), PHP_EOL;
