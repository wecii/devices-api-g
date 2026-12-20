# Devices API — Future Improvements & Production Evolution

**Durum:** Öneri / future work — uygulanmış özellikler değildir.  
**Referans:** Devices API Engineering Specification & Implementation Plan v1.0.  
**Amaç:** Challenge kapsamını büyütmeden, gerçek kullanım koşullarında sistemi hangi gerekçelerle ve hangi sırada geliştireceğimizi tanımlamak.

Bir iyileştirme değiştiğinde bu belgeyi ve [İngilizce sürümünü](IMPROVEMENTS.md) birlikte güncelleyin.

## 1. Temel yaklaşım

Mevcut baseline Go, net/http, PostgreSQL, pgx, transaction içi row locking, tek instance üzerinde striped locking ve process içi bounded SSE event hub kullanır. Bu yaklaşım challenge için bilinçli olarak küçük tutulmuştur. Kalıcı cihaz verisi, domain invariant'ları ve commit sonrası notification zorunludur; disconnect veya restart sonrası kaçırılan notification'ların recovery'si zorunlu değildir.

Bu belge baseline'ın yerine geçmez. Geliştirme agent'ı buradaki önerileri otomatik olarak implementasyon backlog'una almamalıdır. Önce ENGINEERING.md kapsamındaki tüm acceptance criteria tamamlanmalı ve doğrulanmalıdır. Gerçek kod incelenmeden aşağıdaki sınırlılıkların mevcut implementasyonda kesin olarak bulunduğu varsayılmamalıdır.

Her öneri bir probleme karşılık gelir. Kafka, Redis, Kubernetes veya microservice kullanmak tek başına bir iyileştirme değildir. Yeni bileşen ancak ölçülebilir bir ihtiyaç, açık bir failure mode veya yeni bir ürün gereksinimi ortaya çıktığında eklenmelidir.

## 2. Önceliklendirme

| ID | İyileştirme | Öncelik | Tetikleyici | Karmaşıklık |
|---|---|---|---|---|
| I01 | Authentication ve authorization | P1 | Güvenilmeyen ağdan erişim | Orta |
| I02 | Resource limits ve rate limiting | P1 | Dış client veya artan trafik | Düşük-orta |
| I03 | Metrics, tracing ve SLO | P1 | Production işletimi | Düşük-orta |
| I05 | Versioning ve conditional updates | P1 | Birden fazla bağımsız writer | Orta |
| I06 | Idempotency ve belirsiz commit yönetimi | P1 | Otomatik client retry | Orta |
| I07 | Transactional outbox | P2 | Commit edilmiş event kaybı kabul edilemez | Orta-yüksek |
| I08 | Multi-instance notification fanout | P2 | Birden fazla API replica | Orta-yüksek |
| I09 | Replay ve client resynchronization | P2 | Disconnect sonrası event geçmişi gerekli | Yüksek |
| I10 | Audit trail | P2 | İzlenebilirlik / compliance ihtiyacı | Orta |
| I11 | DB resilience ve disaster recovery | P1 | Kalıcı production verisi | Orta |
| I12 | Deployment ve migration güvenliği | P1 | Kesintisiz release ihtiyacı | Orta |
| I13 | Load, resilience ve contract testing | P1 | Production readiness doğrulaması | Orta |
| I14 | Subscription filtreleme | P3 | Çok sayıda ilgisiz event | Düşük-orta |
| I15 | Domain lifecycle ve soft delete | P3 | Yeni iş kuralları | Orta |

P1: ilgili production koşulu oluştuğunda öncelikli. P2: yeni reliability veya scale contract'ı gerektiren gelişim. P3: ürün ihtiyacına bağlı. Bunlar challenge acceptance öncelikleri değildir.

## 3. Güvenlik ve erişim kontrolü

### I01 — Authentication ve authorization

**Problem:** Baseline güvenilen local ortamı hedefler. Herhangi bir dış client'ın cihaz değiştirmesi, silmesi veya tüm event'leri izlemesi kabul edilemez.

**Öneri:** Mevcut bir identity provider ile OAuth 2.0/OIDC tabanlı access token doğrulaması; kendi identity sistemimizi yazmayalım. Read, write, delete ve subscribe yetkilerini ayrı scope veya role olarak modelleyelim. JWT kullanılıyorsa signature, issuer, audience, expiration ve key rotation doğrulansın. Service-to-service erişimde uygun client credentials akışı değerlendirilsin. Multi-tenant gereksinim doğarsa tenant ID, tüm DB sorgularına ve event filtrelerine dahil edilsin; sadece HTTP katmanında kontrol yeterli değildir.

SSE için browser EventSource'un custom Authorization header sınırlılığı dikkate alınmalı. Same-origin güvenli cookie veya fetch tabanlı stream client değerlendirilebilir; uzun ömürlü token URL query string'e konmamalıdır. Token expiry/revocation sonrası açık stream'in nasıl kapatılacağı belirlenmelidir. TLS, restrictive CORS, cookie kullanılıyorsa CSRF koruması ve least-privilege DB rolleri eklenmelidir.

**Trade-off:** Identity bağımlılığı ve yetki yönetimi karmaşıklığı. Tenant modeli gerçek ihtiyaç olmadan eklenmemeli.

**Doğrulama:** 401/403 ayrımı, yetkisiz mutation, başka tenant verisine ve event'ine erişim, expired token, key rotation, açık stream yetki kaybı testleri.

### I02 — Rate limiting ve resource protection

Baseline body limit, subscriber limit, bounded queue ve deadline gibi korumalar öngörür. Bunları dış trafik için identity bazlı request limit, SSE connection quota, global admission control ve DB pool saturation yönetimiyle tamamlarım. Uzun SSE bağlantıları normal HTTP concurrency limitinden ayrı değerlendirilir. Rate limit aşımında 429 ve uygun Retry-After, geçici kapasite yetersizliğinde 503 kullanılır. Client retry'larında exponential backoff ve jitter önerilir.

Tek instance için local token bucket yeterli olabilir. Birden fazla instance için gerçekten global quota gerekiyorsa gateway veya shared limiter kullanılır. Reverse proxy arkasında forwarded IP yalnızca güvenilen proxy'den kabul edilir. Limitler config ile ayarlanır, yük testiyle belirlenir.

**Doğrulama:** Burst trafik, connection flood, slow client, oversized payload, DB pool exhaustion ve normal client'ların etkilenmemesi.

## 4. Observability ve işletim

### I03 — Metrics, tracing ve SLO

Structured log baseline'ını Prometheus/OpenTelemetry uyumlu instrumentation ile genişletirim. Amaç bir dashboard üretmekten önce sistemin hangi noktada bozulduğunu anlayabilmektir.

| Sinyal | Örnek ölçüm | Neden |
|---|---|---|
| HTTP | Request rate, error rate, p50/p95/p99 latency | API sağlığı |
| PostgreSQL | Query latency, pool wait, active connections | DB bottleneck |
| Concurrency | Stripe wait, row lock wait, transaction duration | Contention |
| SSE | Active subscribers, queue overflow, disconnect reason | Fanout sağlığı |
| Event | Commit-to-enqueue latency, enqueue failures | Notification pipeline |
| Runtime | Goroutine count, heap, GC | Leak ve kaynak baskısı |
| Outbox (eklenirse) | Pending count, oldest pending age, retry count | Delivery backlog |

Device ID, request ID veya kullanıcı ID gibi yüksek cardinality değerleri metric label yapmam. Bunları gerektiğinde structured log/trace attribute olarak kullanırım; secret ve hassas veri loglanmaz. SSE stream duration ile normal REST request latency ayrı ölçülür. Enqueue başarısı client'ın event'i işlediğini kanıtlamaz; delivery metric'leri bu ayrımı korur.

Örnek başlangıç hedefleri: normal CRUD için p95 200 ms altında, başarılı commit'ten hub enqueue'ya p95 100 ms altında, aylık API availability %99.9. Bunlar ölçülmüş sonuç değil, workload ve iş ihtiyacına göre onaylanacak aday SLO'lardır. Alert'ler error budget burn, sustained DB saturation ve event backlog üzerinden oluşturulur. Readiness ve liveness ayrımı korunur.

**Doğrulama:** Kontrollü DB yavaşlığı, queue overflow ve hata senaryolarında beklenen metric/log/trace oluşmalı; dashboard ve runbook üzerinden sorunun yeri bulunabilmeli.

## 5. API ve persistence geliştirmeleri

### I05 — Optimistic concurrency ve versioning

**Problem:** Row locking domain doğruluğunu korur fakat eski GET sonucuna dayanarak PUT yapan client'ın başka bir client'ın güncellemesini ezmesini her durumda engellemez.

**Öneri:** Device'a monoton artan `version BIGINT` ekle; gerçek mutation ile aynı transaction içinde artır. GET/PUT/PATCH response'larında strong ETag üret. Client `If-Match` ile beklediği versiyonu bildirir. Version uyuşmazlığında 412 Precondition Failed; zorunlu conditional request politikası seçilirse eksik header için 428. Domain conflict için mevcut 409 korunur. DELETE de conditional olabilir. Eski client uyumluluğu için başlangıçta opt-in tercih edilebilir.

Row lock ve domain validation korunur; ETag bunların yerine geçmez. No-op update version artırmayabilir. State event'ine deviceVersion eklenebilir; ancak name-only update'ler de version artırdığı için event version boşluğu tek başına kayıp state event kanıtı değildir. Gerekirse ayrı stateSequence tanımlanır.

**Doğrulama:** Aynı ETag ile iki concurrent update'den yalnızca biri başarılı; stale delete reddedilir; domain invariant'ları conditional request ile aşılamaz.

### I06 — Idempotency ve ambiguous commit

**Problem:** Client timeout alabilir fakat DB işlemi commit edilmiş olabilir. POST retry duplicate device oluşturabilir; mutation retry yeni bir state geçişine yol açabilir.

**Öneri:** Özellikle POST için Idempotency-Key desteği. Key, authenticated caller/tenant ve operation scope ile birlikte unique olmalı. Request fingerprint, response status ve gerekli response verisi aynı DB transaction içinde persist edilmeli. Aynı key + aynı payload önceki sonucu döndürür; farklı payload conflict üretir. Concurrent duplicate request'ler unique constraint ile serialize edilir. TTL ve cleanup politikası belirlenir; TTL sonrasında aynı key'in tekrar çalışabileceği belgelenir. State event yalnızca ilk başarılı gerçek mutation için oluşturulur.

Commit outcome belirsizliğinde kör retry yerine idempotency kaydı veya GET ile reconciliation yapılır. PUT/DELETE'in HTTP anlamında idempotent olması her response'un aynı olacağı veya her concurrent senaryonun güvenli olduğu anlamına gelmez. PATCH genel olarak otomatik retry-safe varsayılmamalı.

**Doğrulama:** Commit sonrası response kaybı, aynı key ile concurrent create, payload mismatch, rollback, TTL ve restart sonrası retry.

## 6. Event reliability ve horizontal scaling

### I07 — Transactional outbox

**Problem:** Baseline DB commit ile process içi publish arasında crash window bırakır. Challenge recovery istemediği için bu bilinçli kabul edilmiştir. Production'da commit edilmiş state değişikliğinin event'i kaybolmamalıysa contract değişir.

**Öneri:** Device update ve outbox insert aynı PostgreSQL transaction içinde gerçekleşir. Outbox kaydı eventId, deviceId, previousState, newState, deviceVersion/stateSequence, occurredAt ve delivery metadata içerir. Rollback her iki kaydı da geri alır. Commit sonrası worker pending kayıtları okuyup broker'a veya tanımlanmış delivery katmanına yayınlar. Başarılı publish sonrası kayıt delivered olarak işaretlenir.

```mermaid
flowchart LR
  A[Device mutation] --> T[DB transaction]
  T --> D[(Devices)]
  T --> O[(Outbox)]
  O --> W[Relay worker]
  W --> B[Event transport]
  B --> S[SSE gateways]
```

Worker için bounded batch, retry backoff, lease/claim, stuck record recovery ve retention gerekir. `FOR UPDATE SKIP LOCKED` worker claim için kullanılabilir; uzun network çağrısı boyunca DB transaction açık tutmak yerine lease tabanlı claim değerlendirilebilir. Publish başarılı olup delivered flag yazılamazsa duplicate event oluşabilir. Bu nedenle at-least-once relay ve eventId deduplication tasarlanır; exactly-once client delivery vaat edilmez.

Per-device ordering için sequence ve partition/worker serialization gerekir. Birden fazla worker'ın SKIP LOCKED kullanması tek başına ordering sağlamaz. Poison event için retry limiti, alert ve manuel recovery politikası tanımlanır; sonraki event'lerin geçip geçemeyeceği ordering contract'ına bağlıdır.

**Trade-off:** Ek tablo, worker, disk, cleanup ve operasyon maliyeti. Outbox tek başına disconnected SSE client'a replay sağlamaz.

**Doğrulama:** Commit sonrası process kill, rollback, broker outage, publish sonrası worker crash, duplicate, lease expiry ve per-device ordering testleri.

### I08 — Multi-instance fanout

**Mevcut davranış:** API replica'ları aynı PostgreSQL primary'ye bağlandığında satır kilitleri ve transaction'lar cihaz güncellemelerini ve marka kurallarını süreçler arasında korur. Cihaz başına striped mutex, commit ile local SSE hub'a ekleme arasındaki sırayı yalnızca aynı süreçte korur. Instance A'nın hub'ı, instance B'nin SSE bağlantılarına erişemez. Sticky session bir istemciyi aynı replica'ya yönlendirebilir, ancak farklı istemcilerden gelen yazımların bütün abonelere ulaşmasını sağlamaz.

**Yerel doğrulama:** İki ayrı API süreci, tek PostgreSQL ve her sürece doğrudan açık bir SSE bağlantısıyla denendi. A üzerinden marka oluşturma ve cihaz state değişikliği yapıldığında yalnızca A `brands.changed` ve `device.state.changed` üretti. B, GET ile yeni state'i gördü ve in-use cihazın silinmesini ve markasının yeniden adlandırılmasını 409 ile reddetti. Farklı süreçlere eşzamanlı gönderilen name ve state PATCH isteklerinin iki değişikliği de veritabanına yansıdı.

**İlk aşama:** Canlı, best-effort SSE yeterliyse mevcut PostgreSQL üzerinden `LISTEN/NOTIFY` kullan. Ek broker gerektirmez. Uygulama kapsamı orta düzeydedir ve aşağıdaki adımları içerir.

1. State değişiklikleri ile marka oluşturma, yeniden adlandırma ve silme bildirimlerini ilgili veri yazımıyla **aynı transaction** içinde `pg_notify` ile kuyruğa al. PostgreSQL bildirimi başarılı commit sonrası iletir ve rollback'te düşürür. Device state payload'ı mevcut event alanlarını taşımalı. Değişiklik yapmayan veya reddedilen işlemler event üretmemeli. Marka oluşturma da açık transaction sınırına alınmalı.
2. Her API replica'sı PostgreSQL primary'de ayrı, uzun ömürlü bir `LISTEN` bağlantısı açsın. Gelen bildirimi yalnızca kendi bounded SSE hub'ına aktarsın. Bu modda yazan instance da kendi event'ini listener üzerinden almalı. Yerel publish yolu kapatılarak çift event önlenir. PostgreSQL bildirimi commit sırasıyla ilettiğinden, listener event'leri sırayla hub'a aktarırsa aynı cihaz için katılımcı replica'larda sıra korunur.
3. Listener koptuğunda backoff ile yeniden bağlanıp tekrar `LISTEN` et. Kesintide mevcut SSE oturumlarını kapat veya istemcileri açıkça yeniden senkronize et. Yeni SSE oturumları açılmadan listener hazır olmalı. İstemci bağlantıyı kurduktan sonra `GET /devices` ve `GET /brands` ile güncel durumu alır. Kesinti sırasında gerçekleşen ara geçişler tekrar oynatılmaz.
4. Compose'taki sabit host portu yerine tek public giriş olarak SSE uyumlu reverse proxy kullan. Proxy buffering kapalı olmalı ve idle timeout 20 saniyelik heartbeat'ten uzun olmalı. PostgreSQL bağlantı bütçesinde replica başına HTTP pool'u ve listener bağlantısını hesaba kat. Listener sağlığı ve bildirim kuyruğu izlenmeli.
5. Önce tek replica ile yeni event yoluna geçip doğrula, sonra replica ekle. Aynı anda eski local publish yoluyla ve yeni DB event yoluyla çalışan writer'lar ortak fanout garantisi vermez.

[PostgreSQL 17 NOTIFY](https://www.postgresql.org/docs/17/sql-notify.html) · [PostgreSQL 17 LISTEN](https://www.postgresql.org/docs/17/sql-listen.html)

**Kabul testleri:** A ve B SSE aboneleri, hangi replica yazarsa yazsın her başarılı değişikliği bir kez görmeli. Eşzamanlı state güncellemeleri iki akışta da aynı cihaz sırasını korumalı. Rollback, 409 ve no-op event üretmemeli. Listener kopuşu, replica restart ve yavaş istemci senaryolarında tekrar bağlantı sonrası GET güncel durumu göstermeli.

**Kalıcı teslimat:** Kesinti sırasında kaçan event'leri replay etmek ürün gereksinimi olursa I07/I09 kapsamında transactional outbox, kalıcı event log ve cursor tasarla. Broker seçilirse consumer group yük dağıtımı ile gateway'lere broadcast ayrı tasarlanmalı. Global sıra gerekmiyor.

### I09 — Replay ve client resynchronization

**Problem:** Baseline reconnect sonrası GET ile güncel state'i okuyabilir, ancak snapshot ile subscribe arasında event kaçırma yarışı vardır. Her state geçişinin bilinmesi gereken client için bu yeterli değildir.

**Öneri:** Durable event log ve SSE `id` / `Last-Event-ID` contract'ı. Cursor ordering ve retention açık tanımlanır. Replay'den live stream'e geçişte gap veya duplicate oluşmaması için watermark ve buffered handoff kullanılır. Global DB sequence'in allocation sırası commit sırasıyla aynı olmayabileceği için salt auto-increment ID üzerinden commit-order cursor garantisi verilmez; broker offset veya doğrulanmış ordered log stratejisi seçilir. Partitioned transport varsa cursor birden fazla partition offset'ini temsil edebilir.

Cursor retention dışındaysa açık resync-required davranışı; client snapshot alıp yeni stream cursor'ıyla devam eder. Snapshot ve cursor aynı consistency boundary ile ilişkilendirilmelidir. Yalnızca güncel state gereken client için version-aware GET ve reconnect resync daha ucuzdur. Client acknowledgement gerekiyorsa SSE tek başına yeterli değildir; ayrı ack contract'ı gerekir.

**Doğrulama:** Disconnect sırasında mutation, replay/live boundary, expired cursor, duplicate delivery, out-of-order event ve snapshot race.

### I14 — Subscription filtreleme

Çok sayıda cihaz ve client olduğunda her event'i herkese göndermek O(subscriber count) fanout maliyeti yaratır. Device ID, brand veya tenant bazlı subscription filtreleri değerlendirilebilir. Authorization filtrelemeden önce uygulanır. Brand değişebildiği için filtre semantiği (event anındaki brand mi, mevcut brand mi?) açık olmalıdır. Subscription index ve bounded per-client queue korunur. Filtreli stream'de global sequence boşlukları normal olabilir.

**Doğrulama:** İlgili/ilgisiz event, filtre değişimi, yetki sınırı, yüksek fanout ve slow subscriber.

## 7. Domain ve veri yönetişimi

### I10 — Audit trail

State notification bir audit log değildir. Notification best-effort olabilir ve name/brand değişikliği veya delete içermeyebilir. Operasyonel izlenebilirlik gerekirse append-only audit kaydı oluşturulur: actor, action, deviceId, timestamp, request correlation ID, gerekli before/after alanları. Audit kaydı mutation ile aynı transaction içinde yazılır. Başarısız yetki denemeleri ayrı security log olabilir. Audit retention, erişim yetkisi, redaction ve tamper resistance iş gereksinimine göre belirlenir. Silinen device için audit kaydını cascade delete ile kaybetmemek gerekir.

**Doğrulama:** Update/delete sonrası audit, rollback sonrası başarılı audit olmaması, yetkisiz audit erişimi ve retention.

### I15 — Lifecycle, soft delete ve DB-level invariants

Yeni ürün gereksinimi varsa state transition policy genişletilebilir; mevcut challenge tüm geçerli state geçişlerini yasaklamaz. Yeni state veya geçiş kuralı eklemek domain contract değişikliğidir. Soft delete, restore, retention ve uniqueness davranışı birlikte tasarlanmalıdır. Soft delete varsayılan GET/list sonuçlarında görünmemeli; in-use cihazı silme yasağı soft delete ile aşılamamalıdır.

Başka uygulamalar doğrudan DB'ye yazacaksa application validation tek başına yeterli olmayabilir. Immutable created_at ve old/new state'e bağlı update/delete kuralları PostgreSQL trigger veya kontrollü write procedure ile ikinci savunma katmanına alınabilir. CHECK constraint eski satırı karşılaştırmaz. Domain kurallarını iki yerde tutmanın drift maliyeti vardır; mümkünse tek yetkili writer ve restricted DB privileges tercih edilir. Trigger eklenirse application ve DB policy uyumu test edilmelidir.

## 8. Infrastructure ve operational resilience

### I11 — PostgreSQL availability, backup ve recovery

Production verisi için managed PostgreSQL, automated backup, point-in-time recovery, encryption ve uygun HA topolojisi değerlendirilir. RPO/RTO iş sahibiyle belirlenir; örneğin RPO 5 dakika ve RTO 30 dakika yalnızca aday hedeftir. Backup varlığı recovery başarısı değildir; restore drill yapılmalıdır. Connection pool replica sayısı ile birlikte hesaplanmalı, DB connection budget aşılmamalıdır. Failover sırasında transaction outcome belirsiz olabilir; idempotency ve reconciliation gerekir. Read replica ancak read workload gerektirirse kullanılır; replica lag nedeniyle read-after-write veya domain validation için primary tercih edilir.

**Doğrulama:** Restore, failover, pool saturation, network interruption ve veri bütünlüğü kontrolleri.

### I12 — Deployment ve migration güvenliği

Baseline Docker Compose local kullanım için yeterlidir. Production'da CI/CD ile immutable image, dependency/image scanning, SBOM, secret management ve rollback stratejisi eklenir. Migration tek yetkili job ile çalıştırılır. Expand-contract yaklaşımı: önce backward-compatible schema ekle, uyumlu kod deploy et, gerekiyorsa backfill yap, eski kolonları sonraki release'te kaldır. Büyük index oluşturma veya DDL lock etkisi önceden ölçülür. App rollback her zaman schema rollback anlamına gelmez.

SSE bağlantıları rolling deployment sırasında kesilebilir; graceful drain, bounded shutdown ve client reconnect jitter gerekir. Replay yoksa kesinti sırasında event kaybı belgelenir. Load balancer idle timeout heartbeat aralığıyla uyumlu, proxy buffering kapalı olmalı. Kubernetes ancak operasyonel platform zaten varsa veya replica yönetimi gerektiriyorsa düşünülür.

**Doğrulama:** Eski/yeni app sürümü aynı schema üzerinde, migration failure, rolling deploy, rollback, SSE reconnect ve clean environment startup.

## 9. Verification ve performans

### I13 — Risk bazlı test kapsamını büyütme

Baseline unit, HTTP, gerçek PostgreSQL integration ve race detector testlerini öngörür. Production öncesi aşağıdaki ek kanıtları üretirim:

- Load test: ayrı read-heavy, write-heavy, mixed ve SSE-heavy workload; aynı device üzerinde contention ile farklı device'lar ayrı ölçülür.
- Soak test: uzun süre açık SSE bağlantıları, reconnect churn, goroutine/heap/pool trendi.
- Failure injection: DB timeout, connection loss, commit belirsizliği, process kill, slow subscriber, broker outage (broker eklenirse).
- Property/model-based test: rastgele geçerli/geçersiz state ve mutation dizilerinin domain invariant'larını koruması; concurrent history'nin izin verilen serial sonuçlarla uyumu.
- Contract test: OpenAPI request/response uyumu, SSE framing, backwards compatibility ve error codes.
- Fuzz test: JSON parsing, PATCH presence/null, UUID, cursor ve filter parsing.
- Security test: authorization bypass, tenant isolation, oversized request, token expiry, dependency vulnerabilities.

Go race detector yalnızca memory race'lerini yakalar; DB logical race testleri ayrıca gereklidir. Concurrency testlerinde sabit sleep yerine barrier ve controlled transaction kullanılır. Benchmark raporu Go/DB sürümü, donanım, dataset büyüklüğü, connection sayısı, request mix ve test süresini içermelidir. Ölçülmemiş throughput veya latency iddiası yapılmamalıdır.

Performans optimizasyonu sırası: ölç → bottleneck belirle → küçük değişiklik → aynı workload ile yeniden ölç → correctness regression test. Cache ancak DB read bottleneck kanıtlanırsa düşünülür; mutable device state için invalidation ve stale read maliyeti vardır. Cache üzerinden domain validation yapılmaz.

## 10. Aşamalı evolution planı

| Aşama | İçerik | Geçiş koşulu |
|---|---|---|
| 0 — Challenge | ENGINEERING.md baseline | Tüm zorunlu kriterler ve test kanıtları |
| 1 — Production hardening | Auth, rate limit, metrics, backup, deployment, load test | Dış erişim ve işletim ihtiyacı |
| 2 — API maturity | ETag, idempotency, audit | Veri büyümesi, concurrent client veya retry ihtiyacı |
| 3 — Reliability | Outbox, durable transport, deduplication | Commit edilmiş event kaybı kabul edilemez |
| 4 — Scale | Multi-instance fanout, filtered subscription | Tek instance kapasitesi veya HA ihtiyacı |
| 5 — Advanced delivery | Replay, snapshot/cursor consistency, client ack gerekirse | Offline client'ın event geçmişi zorunlu |

Aşamalar katı takvim değildir. Örneğin sadece HA gerekiyorsa durable replay olmadan multi-instance fanout seçilebilir. Audit veya idempotency ihtiyacı varsa daha erken yapılabilir. Her aşamada mevcut API contract, domain invariant'ları ve test suite korunur.

## 11. Mülakatta nasıl anlatırım?

> I intentionally kept the implementation small: a single Go service, PostgreSQL transactions, and an in-process SSE hub. The core challenge is correctness under concurrent mutations and publishing notifications only after a successful commit. The specification does not require recovery of missed notifications, so introducing a durable broker or transactional outbox would add complexity without satisfying an additional mandatory requirement. If this service were exposed to production traffic, I would first harden access control, observability, resource limits, database recovery and deployment. If notification loss became unacceptable, I would introduce a transactional outbox and an appropriate event transport, with explicit ordering, deduplication and replay semantics where required.

Bu metin ancak baseline gerçekten uygulanmış ve doğrulanmışsa geçmiş zamanla kullanılmalıdır. Aksi halde planned approach olarak anlatılmalıdır.

**Olası follow-up soruları:**

| Soru | Cevabın özü |
|---|---|
| Why not Kafka from day one? | Replay zorunlu değil; operasyonel maliyet ve scope. |
| What if the process crashes after commit? | Baseline event kaybedebilir; outbox ile durable relay. |
| How would you scale horizontally? | DB invariant'ları korunur; shared event transport ve gateway fanout gerekir. |
| Does outbox guarantee exactly once? | Hayır; duplicate mümkündür, idempotent consumer gerekir. |
| How do you prevent stale client writes? | Version + ETag/If-Match; DB transaction korunur. |
| How do you handle a million devices? | Ölçüm, keyset pagination, uygun index ve bounded resources. |
| How do you prove production readiness? | Gerçek test, metrics, restore drill, load ve failure evidence. |

## 12. Agent handoff ve teslimat kuralları

1. Bu dosyayı future-work reference olarak kullan; baseline kapsamını değiştirme.
2. Mevcut implementasyonu incelemeden hiçbir öneriyi kesin eksiklik olarak raporlama.
3. Challenge için gerekli olmayan özellikleri sırf değerlendirme kriterinde production readiness geçtiği için ekleme.
4. README'de yalnızca gerçekten mevcut sınırlılıkları ve en anlamlı 3–5 future improvement'ı özetle.
5. Uygulanmış, test edilmiş, önerilmiş ve kapsam dışı işleri ayrı etiketle.
6. Teslimat dokümantasyonu İngilizce olsun; internal planın tamamını public repository'ye taşımak zorunlu değildir.
7. Yeni bir improvement seçilirse önce trigger, acceptance criteria, compatibility ve failure semantics belirle; sonra implementasyon ve verification yap.

**Sonuç:** Sistemin olgunluğu kullanılan teknoloji sayısıyla değil, açıkça tanımlanmış garantiler, kontrollü failure davranışı, ölçülebilir performans ve işletilebilirlikle artar. Challenge için küçük çözüm doğru olabilir; production ihtiyaçları değiştiğinde mimari de gerekçeli olarak evrilmelidir.
