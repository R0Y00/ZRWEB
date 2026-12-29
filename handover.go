package main

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strings"
)

// A local, explicit snapshot for another site owner. Never call this from a
// request or the regular startup path. The URL is not used for any network I/O.
func writeHandover(dir, site string) error {
	u, err := url.Parse(site)
	if err != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil ||
		(site != "https://"+u.Host && site != "https://"+u.Host+"/") {
		return errors.New("请填写宝塔绑定的 HTTPS 根地址，不带路径、参数或账号")
	}
	site = "https://" + u.Host
	root, err := os.OpenRoot(dir)
	if err != nil {
		return err
	}
	defer root.Close()
	if _, err := root.Lstat(".support-lab"); !os.IsNotExist(err) {
		return errors.New("不能从隔离客服目录生成整站交接文件")
	}
	raw, err := root.ReadFile("config.json")
	if err != nil {
		return err
	}
	cfg := defaults()
	if json.Unmarshal(raw, &cfg) != nil || !cfg.valid() {
		return errors.New("config.json 无效")
	}
	if (cfg.Support.Mode != "live" && cfg.Support.Mode != "off") ||
		(cfg.Delivery.Mode != "live" && cfg.Delivery.Mode != "test" && cfg.Delivery.Mode != "off") {
		return errors.New("请核对客服与交付的环境配置")
	}

	// Match the filenames used by open, openSupport and newCenter. Even a
	// paused module may have a complete set of keys that must be preserved.
	secrets := map[string]string{}
	readKey := func(name string) error {
		b, err := root.ReadFile(name)
		if err != nil {
			return err
		}
		value := strings.TrimSpace(string(b))
		if len(value) < 32 || (strings.Contains(name, "/") && len(value) != 64) {
			return fmt.Errorf("凭据格式异常，请核对 %s", name)
		}
		secrets[name] = value
		return nil
	}
	for _, name := range []string{"admin.secret", "sync.secret"} {
		if err := readKey(name); err != nil {
			return err
		}
	}
	for _, module := range []struct {
		path, mode, primary string
		roles               []string
	}{
		{"support-live", cfg.Support.Mode, "staff", []string{"read", "reply", "operate", "project"}},
		{"delivery", cfg.Delivery.Mode, "server", []string{"final-test", "final-upload", "final-publish", "preview-test", "preview-upload", "preview-publish"}},
	} {
		if _, err := root.Stat(module.path); module.mode == "off" && os.IsNotExist(err) {
			continue
		}
		prefix := module.path + "/keys/"
		if err := readKey(prefix + module.primary + ".secret"); err != nil {
			return err
		}
		for _, shop := range []string{"main", "branch02"} {
			for _, role := range module.roles {
				if err := readKey(prefix + shop + "-" + role + ".secret"); err != nil {
					return err
				}
			}
		}
	}
	shops, err := handoverShops(dir, site)
	if err != nil {
		return err
	}
	const filename = "整站交接.json"
	err = writePrivateConfig(root, filename, M{
		"format": "zrweb-handover-v1", "created_at": now(), "site_url": site,
		"admin_url": site + "/admin", "api_base": site + "/api/v1",
		"support_api": site + "/api/v1/support", "delivery_api": site + "/api/v1/deliveries",
		"shops": shops, "config": cfg, "secrets": secrets,
		"notice": "仅供同级管理员保管。admin.secret 登录管理后台，sync.secret 用于收件同步，staff.secret 登录客服。server.secret 用于服务器加密恢复，勿填入客户端。停用模块的密钥不授予在线访问。",
	})
	if err != nil {
		return err
	}
	fmt.Printf("已生成 %s（%d 项凭据，客服 %s，交付 %s）。仅交给同级管理员，交接后删除此副本。\n",
		filepath.Join(dir, filename), len(secrets), cfg.Support.Mode, cfg.Delivery.Mode)
	return nil
}

func writePrivateConfig(root *os.Root, filename string, config M) error {
	data, err := json.MarshalIndent(config, "", "  ")
	if err != nil {
		return err
	}
	temp := ".private-config-" + id("")
	f, err := root.OpenFile(temp, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return err
	}
	defer root.Remove(temp)
	_, err = f.Write(append(data, '\n'))
	if err == nil {
		err = f.Sync()
	}
	closeErr := f.Close()
	if err != nil {
		return err
	}
	if closeErr != nil {
		return closeErr
	}
	return root.Rename(temp, filename)
}

// Read just the two entry links. Do not initialize an empty database or
// include customer files, orders, browser sessions or per-order pickup codes.
func handoverShops(dir, site string) (map[string]M, error) {
	path, err := filepath.Abs(filepath.Join(dir, "inbox.db"))
	if err != nil {
		return nil, err
	}
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() {
		return nil, errors.New("请核对数据目录中的 inbox.db")
	}
	dsn := url.URL{Scheme: "file", Path: filepath.ToSlash(path), RawQuery: "mode=ro"}
	db, err := sql.Open("sqlite", dsn.String())
	if err != nil {
		return nil, err
	}
	defer db.Close()
	rows, err := db.Query("SELECT id,name,token,active FROM shops WHERE id IN ('main','branch02')")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	shops := map[string]M{}
	for rows.Next() {
		var shop, name, token string
		var active bool
		if err := rows.Scan(&shop, &name, &token, &active); err != nil {
			return nil, err
		}
		shops[shop] = M{"name": name, "active": active, "inbox_url": site + "/s/" + token}
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if len(shops) != 2 {
		return nil, errors.New("两店收件入口不完整")
	}
	return shops, nil
}
