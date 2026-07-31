# zhongshanyankebooking

## 部署说明

这是一个 Go 程序，启动后会：

- 在当前目录读取或生成 `config.json`
- 开启本地 Web 管理页 `http://127.0.0.1:8080`
- 通过页面在线修改配置并查看最近 100 条日志

## 运行环境

- Go 1.25.0 或兼容版本

## 本地启动

直接运行：

```bash
go run .
```

或编译后运行：

```bash
go build -o zhongshanyankebooking .
./zhongshanyankebooking
```

启动后浏览器打开：

```text
http://127.0.0.1:8080
```

## 配置文件

程序会在项目目录维护一个 `config.json` 文件。仓库中提供了一份脱敏模板 [config.example.json](./config.example.json)。

字段说明：

- `MPSessionID`
- `FeishuWebhookURL`
- `DeptID`
- `IntervalSeconds`
- `NotificationFilterRegex`：可选 Go 正则；留空时不过滤，填写后仅通知匹配医生、职称、科室、日期、时段、号别、费用或余号的有号记录
- `Remark`

推荐直接在 Web 管理页里修改这些值，不需要手动编辑文件。

`MPSessionID` 对应微信小程序请求头中的 `mp-sessionid`，与旧版 H5 接口的 `JSESSIONID` 不通用。

## Web 管理页

页面默认监听本机：

```text
127.0.0.1:8080
```

页面功能：

- 左侧编辑配置
- 右侧查看最近 100 条日志
- 保存后立即生效

## Docker 部署

如果使用 Docker，建议把配置文件挂载出来，并映射管理页端口：

```bash
docker run --rm \
  -p 8080:8080 \
  -v "$(pwd)/config.json:/app/config.json" \
  your-image-name
```

启动后在宿主机浏览器打开：

```text
http://127.0.0.1:8080
```

## 注意事项

- `config.json` 包含敏感信息，不要提交到仓库
- 如果把管理页改成对外可访问，建议额外加鉴权或反向代理保护
- 建议保留 `config.json` 挂载，避免容器重建后丢失配置
