package main

import (
	"fmt"
	"os"

	"gopkg.in/yaml.v3"
)

// Cluster 描述一个集群的配置项。
type Cluster struct {
	Name       string `yaml:"name"`
	ClusterID  string `yaml:"cluster_id"`
	Kubeconfig string `yaml:"kubeconfig"`
}

// User 登录用户。
type User struct {
	Name     string `yaml:"name"`
	Password string `yaml:"password"`
}

// ScriptVar 脚本的自定义变量。
type ScriptVar struct {
	Name  string `yaml:"name"`
	Value string `yaml:"value"`
}

// Script 描述一个生成 kubeconfig 的脚本。
type Script struct {
	Name string      `yaml:"name"`
	Path string      `yaml:"path"`
	Vars []ScriptVar `yaml:"vars"`
}

// Renew 续期/更新的配置。
type Renew struct {
	Path string      `yaml:"path"`
	Vars []ScriptVar `yaml:"vars"`
}

// DeleteScript 删除时执行的清理脚本配置。
type DeleteScript struct {
	Path string      `yaml:"path"`
	Vars []ScriptVar `yaml:"vars"`
}

// Config 完整配置。
type Config struct {
	Clusters []Cluster     `yaml:"clusters"`
	Users    []User        `yaml:"users"`
	Scripts  []Script      `yaml:"scripts"`
	Renew    *Renew        `yaml:"renew"`
	Delete   *DeleteScript `yaml:"delete"`
}

// LoadConfig 从指定路径读取并解析 config.yaml。
func LoadConfig(path string) (*Config, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("读取配置文件失败: %w", err)
	}
	var cfg Config
	if err := yaml.Unmarshal(data, &cfg); err != nil {
		return nil, fmt.Errorf("解析配置文件失败: %w", err)
	}
	return &cfg, nil
}

// FindUser 根据用户名查找用户，找不到返回 nil。
func (c *Config) FindUser(name string) *User {
	for i := range c.Users {
		if c.Users[i].Name == name {
			return &c.Users[i]
		}
	}
	return nil
}

// FindCluster 根据集群名称查找集群。
func (c *Config) FindCluster(name string) *Cluster {
	for i := range c.Clusters {
		if c.Clusters[i].Name == name {
			return &c.Clusters[i]
		}
	}
	return nil
}

// FindScript 根据脚本名称查找脚本。
func (c *Config) FindScript(name string) *Script {
	for i := range c.Scripts {
		if c.Scripts[i].Name == name {
			return &c.Scripts[i]
		}
	}
	return nil
}
