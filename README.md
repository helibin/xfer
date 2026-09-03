# qiniu-kit

包含两个命令：

- `qiniu-upload`：上传文件、目录、Docker 镜像到七牛中转。
- `qiniu-harbor`：拉取公网镜像或导入本地镜像包，并推送到 Harbor。

## 目录结构

```text
qiniu-kit/
├── .env.example
├── .env
├── lib.sh
├── install.sh
├── bin/
│   ├── qiniu-upload
│   └── qiniu-harbor
└── data/
    ├── tmp/
    ├── logs/
    ├── inbox/
    ├── done/
    ├── failed/
    └── download/
```

脚本数据默认都放在当前 `qiniu-kit/data`，不会写 `/opt/qiniu-transfer` 或 `/data/qiniu-transfer`。

`install.sh` 只会把命令链接到 `/usr/local/bin`：

```text
/usr/local/bin/qiniu-upload  -> qiniu-kit/bin/qiniu-upload
/usr/local/bin/qiniu-harbor  -> qiniu-kit/bin/qiniu-harbor
```

## 安装

```bash
unzip qiniu-kit.zip
cd qiniu-kit
bash install.sh
vim .env
```

如果 `/usr/local/bin` 没有写权限，脚本会自动尝试用 `sudo ln -sfn` 创建命令链接。

依赖：

```bash
apt update
apt install -y docker.io zstd curl ca-certificates
```

另外需要安装七牛 `qshell`，并保证 `qshell` 在 PATH 内。

## qiniu-upload

```bash
qiniu-upload init

qiniu-upload /root/a.zip
qiniu-upload /root/release
qiniu-upload nginx:alpine
qiniu-upload goharbor/harbor-core:v2.12.4
qiniu-upload registry.k8s.io/pause:3.9

qiniu-upload @/root/images.txt

qiniu-upload delete-prefix ovlb/mirror/images/
```

自动判断规则：

```text
@开头       => 镜像列表
本地目录存在 => 上传目录
本地文件存在 => 上传文件
本地路径不存在 => 报错
其他值       => Docker 镜像
```

## qiniu-harbor

```bash
qiniu-harbor login

qiniu-harbor nginx:alpine
qiniu-harbor goharbor/harbor-core:v2.12.4
qiniu-harbor registry.k8s.io/pause:3.9

qiniu-harbor @/root/images.txt
qiniu-harbor ./data/download/xxx.tar.zst
```

默认映射：

```text
nginx:alpine
=> docker.io/library/nginx:alpine   # 拉取源镜像
=> docker/nginx:alpine              # 七牛对象路径 / Harbor 镜像名
=> hub.vlb.cn/mirror/docker/nginx:alpine
```
