# JSON API

API нужен для своих скриптов, ботов и приложений. Все ответы — JSON.

## Токен

Настройки → «API-токены» → «Новый токен». Выберите доступ (только чтение или чтение и запись постов и комментариев) и срок действия. Токен показывается один раз; на сервере хранится только его хеш. Отозвать токен можно там же.

Каждый запрос несёт токен в заголовке:

```sh
curl -H "Authorization: Bearer frm_..." https://forum.example.com/api/v1/me
```

API не принимает cookie сессии, поэтому чужой сайт не может обратиться к нему от вашего имени. Лимит — 120 запросов в минуту на токен (короткими сериями до 30), при превышении — ответ 429 с заголовком `Retry-After`. У заблокированного участника запись запрещена (403), чтение остаётся.

## Методы

| Метод | Путь | Что делает |
|---|---|---|
| GET | `/api/v1/` | список методов |
| GET | `/api/v1/me` | кто вы и может ли токен писать |
| GET | `/api/v1/categories` | категории |
| GET | `/api/v1/posts?page=1&category=2&sort=new\|top\|discussed&q=текст` | лента по 20 постов, `total` — сколько всего |
| GET | `/api/v1/posts/{id}` | пост целиком и все комментарии (`parent_id` у ответов) |
| POST | `/api/v1/posts` | новый пост: `{"title": "...", "content": "...", "categories": [1]}` |
| POST | `/api/v1/posts/{id}/comments` | комментарий: `{"content": "...", "parent_id": 0, "sticker": "b:fire"}` (текст или стикер) |
| GET | `/api/v1/notifications?unread=1` | последние 100 уведомлений |
| GET | `/api/v1/users/{id}` | открытый профиль |

Посты и комментарии через API проходят те же проверки, что и на сайте: запрещённые слова, лимиты для новичков, премодерация (в ответе `"status": "pending"`), закрытые обсуждения. Ошибки приходят как `{"error": "..."}` с кодом 400, 401, 403, 404, 422 или 429.

## Пример

```sh
TOKEN=frm_...
curl -s -H "Authorization: Bearer $TOKEN" "https://forum.example.com/api/v1/posts?sort=top" | jq '.posts[].title'
curl -s -X POST -H "Authorization: Bearer $TOKEN" -H "Content-Type: application/json" \
  -d '{"content":"Спасибо, помогло!"}' https://forum.example.com/api/v1/posts/42/comments
```
