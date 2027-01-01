# nakamise-search

@README.md

## 検査

```sh
docker run -d --name nakamise-test-db -e POSTGRES_PASSWORD=postgres -p 127.0.0.1:5432:5432 postgres:18-alpine
export TEST_DATABASE_URL=postgres://postgres:postgres@127.0.0.1:5432/postgres
make check
go test -race -run TestSearch ./cmd/server  # 1つだけ試す
```

- `TEST_DATABASE_URL` がないと、DBを使うテストは失敗せずに飛ばされます。設定せずに「テストが通った」と判断しないでください。
- 2回目からは `docker start nakamise-test-db` で動きます。Docker が使えない環境では、PostgreSQL 16 以上を直接動かしても構いません。
- NATS はテストの中で起動するので、用意は要りません。

## コードの場所

- `internal/search`: 検索のAPI（`rpc.go`）、イベントの受信と索引作り（`events.go`）、表記の揃え方と索引の印（`text.go`）、読みと言い換え（`reading.go`、`romaji.go`、`synonyms.txt`）、言葉の区切り方と打ち間違いの直し方（`words.go`）、見つからないときの代わり（`suggest.go`）、入力の途中の候補（`complete.go`）、カテゴリ、人気、古い文の更新（`refresh.go`）。
- `internal/store`: sqlc が作るDBの読み書き。
- `cmd/server/main.go`: 組み立て。

## 書き方

- `db/migrations` か `db/queries.sql` を変えたら `make generate` を実行し、できたコードもコミットします。`internal/store` は手で直しません。
- 業務データの変更、イベントの送信（`Outbox.Add`）、操作の記録（`audit.Record`）は、同じトランザクションで行います。
- イベントは2回届くことも、順番が前後することもあります。どちらでも結果が変わらないように書きます。
- 呼び出し元に見せるエラーは `connect.NewError` で返します。それ以外のエラーは、共通部品がログに残し、中身を隠して返します。
- 起動、認証、イベント、他のサービスの呼び出しは [nakamise-service-kit](https://github.com/tsutsumi389/nakamise-service-kit) を使い、ここで作り直しません。
- コメント、エラーの文、コミットの文は日本語で書きます。
- `SearchProducts` と `CountByCategory` の絞り込みの条件と、それに `CountMatches` を加えた3つの言葉の条件は、必ず揃えます。
- 揃え方、読みの印、辞書の版を変えたら、`text.go` の `textVersion` を増やします。保存している文は、起動した後に作り直されます。`synonyms.txt` は探すときだけ使うので、増やさなくて構いません。

## 他のリポジトリと合わせる変更

- APIかイベントを変えるときは、先に [nakamise-contracts](https://github.com/tsutsumi389/nakamise-contracts) を変えて main に入れ、`go get github.com/tsutsumi389/nakamise-contracts@<コミットID>` で取り込みます。
- 版は、タグではなくコミットIDで指定します。
- 動きを変えたら、main に入った後のコミットIDを [nakamise-platform](https://github.com/tsutsumi389/nakamise-platform) の `compose.yaml` の `search` に書きます。書くまで `make up` には反映されません。
- main に入れる前に全体で試すときは、nakamise-platform で `SEARCH_SRC=../nakamise-search make up` と `make e2e` を実行します。
