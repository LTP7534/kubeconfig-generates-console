# 功能
## 1、通过访问8080端口，输入用户名和密码，可以登入到控制页面
## 2、登入页面后，会出现生成kubeconfig选项，和历史记录选项
### 2.1、进入生成kubeconfig的选项内，可以选择集群，然后选择有效时间，权限设置，kubeconfig类型, 还有两个输入框需要填写申请人以及用途。
2.1.1、集群清单可以在config.yaml中获取。
2.1.2、有效时间可以自定义设置天数，或者无限期，默认365天。
2.1.3、kubeconfig类型有"token"或者"证书"两种类型，默认是token类型。
2.1.4、权限级别：namespace级别、集群级别
2.1.5、自定义权限；是一个按钮，点击后，会出现一个输入框提供输入clusterRole的yaml权限配置；若不点击或者点击后但是没有填写内容，则认为不需要设置自定义权限；若点击了并填写了权限，会将自定义权限保留在一个cluster_id-$(date +%s)文件里。
2.1.6、最后会有一个创建的按钮，点击后就会创建对应集群的kubeconfig，每次点击创建，都会有一个随机码id，然后会将"id，申请人，用途，创建时间，结束时间"信息记录到本地sqlite本地数据库里。

### 2.2、进入历史记录选项
2.2.1、会展示id，申请人，用途，创建时间，结束时间（如果是无限，则结束时间为∞）
2.2.2、点击id，会展示创建的实际kubecofig内容。

## 3、功能实现
### 3.1、程序会读取config.yaml文件，config.yaml中记录了集群名称和kubeconfig位置的映射
例如：
```
clusters:
- name: xxxx
  cluster_id: cxziounb
  kubeconfig: /xxx/xxx/xxx.kubeconfig
```
### 3.2、登入的用户只有一个admin用户，用户密码也是记录在config.yaml中
例如
```
users:
- name: admin
  password: changeme
```
### 3.3、在2.1的生成kubeconfig填写结束点击按钮执行创建后，实际程序会调用对应的shell脚本来实际创建，将变量传递给脚本来实现不同的kubeconfig创建
```
KUBECONFIG # kubeconfig文件路径
TYPE # token或者证书 类型
ValidTime # 有效时间，若无期限限制，则为空
Cluster # 集群名称
Namespace  # 若type为Namespace级别的，需要这个变量指定Namespace名称
CustomRole # 自定义权限文件位置, 在2.1.3中填写自定义权限时，指定这个自定义权限的文件位置。
```
### 3.4、脚本位置记录在config.yaml中,如果存在vars的配置，则vars配置的变量若和3.3重名了，会覆盖重名变量和值。如果不重名，则都进行加载。
例如
```
scripts:
- name: xxxxx
  path: /xxx/xxx/xxx.sh
  vars:
  - name: xxx
    value: xxxx
```

