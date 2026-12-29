# Бесплатный запуск на Oracle Cloud

Форум работает круглосуточно на бесплатном сервере Oracle Cloud (Always Free). Адрес вида `https://1-2-3-4.sslip.io` бесплатный и не требует домена, сертификат HTTPS выдаёт Let's Encrypt автоматически.

Что понадобится:

- аккаунт Oracle Cloud (банковская карта нужна только для проверки, на бесплатном уровне списаний нет);
- аккаунт Gmail для писем с подтверждением регистрации;
- Windows PowerShell (SSH в нём уже есть).

## 1. Регистрация в Oracle Cloud

1. Откройте https://www.oracle.com/cloud/free/ и нажмите **Start for free**.
2. **Home Region** выберите ближайший к пользователям, например South Korea Central (Chuncheon) или Japan East (Tokyo). Поменять его потом нельзя, а бесплатные серверы создаются только в нём.
3. Подтвердите почту и карту. Аккаунт активируется за несколько минут, иногда дольше.

## 2. Создание сервера

1. В консоли: **Menu → Compute → Instances → Create instance**.
2. **Image:** нажмите *Change image* и выберите **Canonical Ubuntu 24.04**.
3. **Shape:** *Change shape → Ampere → VM.Standard.A1.Flex*, 1 OCPU и 6 GB памяти (бесплатно до 4 OCPU и 24 GB). Если Oracle пишет *Out of capacity*, попробуйте позже или возьмите *AMD → VM.Standard.E2.1.Micro* (тоже бесплатный, 1 GB памяти; скрипт сам добавит файл подкачки).
4. **Networking:** оставьте создание новой сети и включите *Assign a public IPv4 address*.
5. **Add SSH keys:** выберите *Generate a key pair for me* и нажмите **Save private key**. Положите файл, например, в `C:\Users\<вы>\.ssh\oracle-forum.key`. Без него на сервер не попасть.
6. Нажмите **Create** и дождитесь статуса *Running*. Скопируйте **Public IP address**.

## 3. Открыть порты 80 и 443

Oracle по умолчанию пропускает к серверу только SSH.

1. На странице сервера откройте ссылку на **Subnet**, затем **Security Lists → Default Security List**.
2. **Add Ingress Rules:** Source CIDR `0.0.0.0/0`, IP Protocol `TCP`, Destination Port Range `80,443`. Сохраните.

Брандмауэр внутри самого сервера скрипт откроет сам.

## 4. Пароль приложения Gmail

1. Включите двухэтапную проверку: https://myaccount.google.com/signinoptions/twosv
2. Создайте пароль приложения: https://myaccount.google.com/apppasswords (название любое, например `forum`). Google покажет 16 букв, они понадобятся в шаге 6.

Пароль приложения даёт доступ только к отправке почты от вашего имени и отзывается там же в один клик. Обычный пароль Gmail не подойдёт.

## 5. Подключение к серверу

В PowerShell (замените путь к ключу и IP):

```powershell
icacls "$HOME\.ssh\oracle-forum.key" /inheritance:r /grant:r "$($env:USERNAME):R"
ssh -i "$HOME\.ssh\oracle-forum.key" ubuntu@1.2.3.4
```

Первая команда нужна один раз: SSH отказывается работать с ключом, который могут читать другие пользователи компьютера. На вопрос `Are you sure you want to continue connecting` ответьте `yes`.

## 6. Установка

На сервере:

```bash
curl -fsSL https://raw.githubusercontent.com/xqtkk/forum/main/deploy/oracle-setup.sh -o oracle-setup.sh
bash oracle-setup.sh
```

Скрипт установит Docker, откроет порты, скачает форум и спросит:

- адрес форума: нажмите Enter, чтобы взять бесплатный `…sslip.io`;
- адрес Gmail и пароль приложения из шага 4 (при вводе пароль не отображается).

Первая сборка занимает 3–10 минут. В конце скрипт покажет адрес форума и данные администратора. Они же сохраняются в `~/forum-admin.txt` на сервере; пароль случайный и показывается один раз, сохраните его.

## Обновление

После новых изменений в ветке `main` на GitHub:

```bash
bash ~/forum/deploy/oracle-setup.sh
```

База, загруженные картинки и настройки сохраняются.

## Полезные команды

```bash
cd ~/forum
sudo docker compose ps                  # что запущено
sudo docker compose logs --tail 100     # последние сообщения сервера
sudo docker compose restart             # перезапуск
sudo docker compose exec forum /app/forum-manage -create-moderator   # создать модератора
```

Скачать резервную копию базы себе на компьютер (в PowerShell):

```powershell
ssh -i "$HOME\.ssh\oracle-forum.key" ubuntu@1.2.3.4 "cd forum && sudo docker compose exec -T forum rm -f /data/backups/manual.db && sudo docker compose exec -T forum /app/forum-manage -backup /data/backups/manual.db && sudo docker compose cp forum:/data/backups/manual.db /tmp/forum-backup.db && sudo chmod 644 /tmp/forum-backup.db"
scp -i "$HOME\.ssh\oracle-forum.key" ubuntu@1.2.3.4:/tmp/forum-backup.db .
```

Форум и сам делает копию раз в день, но она лежит на том же сервере: если сервер пропадёт, пропадёт и она.

## Что важно знать

- **Простой.** Oracle может остановить бесплатный сервер, который долго почти ничего не делает. Если это случится, его можно запустить снова в консоли; данные на диске сохраняются. Перевод аккаунта на *Pay As You Go* снимает это ограничение, бесплатные ресурсы при этом остаются бесплатными.
- **Свой домен.** Впишите его в `~/forum/.env` (`FORUM_DOMAIN=forum.example.com`), направьте A-запись домена на IP сервера и выполните `sudo docker compose up -d`: сертификат выпустится сам.
- **Cloudflare перед сервером.** Включите оранжевое облако у A-записи, в *SSL/TLS* выберите **Full (strict)** и добавьте в `~/forum/.env` две строки, чтобы форум видел настоящие адреса посетителей, а не адреса Cloudflare (иначе ограничение частоты запросов будет общим на всех):

  ```
  BEHIND_CLOUDFLARE=1
  CADDY_TRUSTED_PROXIES=173.245.48.0/20 103.21.244.0/22 103.22.200.0/22 103.31.4.0/22 141.101.64.0/18 108.162.192.0/18 190.93.240.0/20 188.114.96.0/20 197.234.240.0/22 198.41.128.0/17 162.158.0.0/15 104.16.0.0/13 104.24.0.0/14 172.64.0.0/13 131.0.72.0/22 2400:cb00::/32 2606:4700::/32 2803:f800::/32 2405:b500::/32 2405:8100::/32 2a06:98c0::/29 2c0f:f248::/32
  ```

  Затем `sudo docker compose up -d`. Список адресов Cloudflare публикует на https://www.cloudflare.com/ips/.
- **Вход через Google, GitHub, Discord.** Ключи добавляются в тот же `.env` (`GOOGLE_CLIENT_ID=…` и т.д., см. [SETUP_RU.md](SETUP_RU.md)), адреса возврата — `https://<ваш адрес>/google/callback` и аналогичные. После правки: `sudo docker compose up -d`.
- **Демо-данные** на сервер не попадают: они загружаются только в режиме разработки.
