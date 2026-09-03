#!/usr/bin/env bash
###
 # @Author: Lybeen
 # @Email: helibin@139.com
 # @Date: 2026-06-15 00:41:10
 # @LastEditTime: 2026-06-15 08:59:12
 # @LastEditors: Lybeen
 # @FilePath: /qiniu-kit/install.sh
###
set -Eeuo pipefail

KIT_HOME="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"

echo "qiniu-kit 安装目录: $KIT_HOME"

mkdir -p "$KIT_HOME/bin"
mkdir -p "$KIT_HOME/data"/{tmp,logs,inbox,done,failed,download}

if [ ! -f "$KIT_HOME/.env" ]; then
  if [ -f "$KIT_HOME/.env.example" ]; then
    cp "$KIT_HOME/.env.example" "$KIT_HOME/.env"
    echo "已创建配置文件: $KIT_HOME/.env"
  else
    cat > "$KIT_HOME/.env" <<EOF
# 七牛
QINIU_AK=""
QINIU_SK=""
QINIU_BUCKET="ovlb"
QINIU_PREFIX="ovlb/mirror"
QINIU_ACCOUNT="ovlb-transfer"

# 工作目录，默认使用当前 qiniu-kit/data
WORKDIR="$KIT_HOME/data"

# 上传线程
THREAD_COUNT="4"

# 七牛已存在同名文件时是否覆盖
OVERWRITE="1"

# 镜像压缩等级
ZSTD_LEVEL="15"

# 上传七牛成功后是否删除本地临时文件
DELETE_LOCAL_AFTER_UPLOAD="1"

# Harbor
HARBOR_REGISTRY="hub.vlb.cn"
HARBOR_PROJECT="mirror"

# 可选，已经 docker login 过可以留空
HARBOR_USERNAME=""
HARBOR_PASSWORD=""
EOF
    echo "已创建默认配置文件: $KIT_HOME/.env"
  fi
else
  echo "配置文件已存在，跳过: $KIT_HOME/.env"
fi

chmod 600 "$KIT_HOME/.env" || true

if [ ! -f "$KIT_HOME/bin/qiniu-upload" ]; then
  echo "ERROR: 缺少 $KIT_HOME/bin/qiniu-upload"
  exit 1
fi

if [ ! -f "$KIT_HOME/bin/qiniu-harbor" ]; then
  echo "ERROR: 缺少 $KIT_HOME/bin/qiniu-harbor"
  exit 1
fi

chmod +x "$KIT_HOME/bin/qiniu-upload"
chmod +x "$KIT_HOME/bin/qiniu-harbor"

install_link() {
  local src="$1"
  local dst="$2"

  if [ -w "$(dirname "$dst")" ]; then
    ln -sf "$src" "$dst"
  else
    sudo ln -sf "$src" "$dst"
  fi

  echo "已安装命令: $dst -> $src"
}

install_link "$KIT_HOME/bin/qiniu-upload" /usr/local/bin/qiniu-upload
install_link "$KIT_HOME/bin/qiniu-harbor" /usr/local/bin/qiniu-harbor

echo
echo "安装完成。"
echo
echo "下一步："
echo "  vim $KIT_HOME/.env"
echo
echo "测试："
echo "  qiniu-upload init"
echo "  qiniu-upload nginx:alpine"
echo "  qiniu-harbor nginx:alpine"