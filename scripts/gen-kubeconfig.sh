#!/bin/bash
# 生成 kubeconfig 的示例脚本。
# 控制台通过环境变量传入以下参数：
#   KUBECONFIG           : 目标集群的 kubeconfig 文件路径
#   ClusterID            : 集群的唯一标识 (cluster_id)
#   TYPE                 : token 或 cert
#   ValidTime            : 有效天数；无期限限制时为空
#   Cluster              : 集群名称
#   Level                : 权限级别: "cluster" 或 "namespace"
#   Namespace            : namespace 级别权限时的命名空间
#   TaskUUID             : 本次创建的唯一 ID
#   CustomClusterRole    : 自定义集群级别权限文件位置（可能为空）
#   CustomNamespacedRole : 自定义 namespace 级别权限文件位置（可能为空）
#   ServiceAccount       : 自定义 serviceAccount 名称（可能为空）
#   KubeconfigOutput     : 生成的 kubeconfig 必须写入的目标文件路径
#   Privatekey 
#   sshUser 
#   sshPass 
# 此外 config.yaml 中 scripts.vars 配置的变量也会注入（同名覆盖上述）。
#
# 本脚本约定：将生成的 kubeconfig 写入 $KubeconfigOutput 文件。

set -euo pipefail

: "${KUBECONFIG:?KUBECONFIG 未设置}"
: "${TYPE:?TYPE 未设置}"
: "${Cluster:?Cluster 未设置}"
: "${KubeconfigOutput:?KubeconfigOutput 未设置}"

export KUBECONFIG=$KUBECONFIG
export PATH=/usr/local/sbin:/bin:/usr/local/bin:/sbin:/bin:/usr/sbin:/usr/bin:/root/bin
if [[ x"$ValidTime" != x ]]
then
    ValidTime_h=$((ValidTime * 24))
    ValidTime_m=$((ValidTime_h * 60))
    ValidTime_s=$((ValidTime_m * 60))
fi

KubeVersion=$(kubectl  get node | grep -E 'master|control-plane' | awk '{if(NR == 1)print $NF}' | grep -oP 'v?\K([0-9]\.[0-9]{1,2})')
KubeApiserver=$(kubectl get  ep  kubernetes -n default --no-headers  -o custom-columns=:.subsets[].addresses[0].ip,:.subsets[].ports[0].port |awk '{print "https://"$1":"$2}')
KubeRoleName="role-${ClusterID//_/-}-${TaskUUID}"
KubeMasterAddr=$(kubectl  get node -o wide | grep -E 'master|control-plane' | grep -oE '[0-9]{1,3}\.[0-9]{1,3}\.[0-9]{1,3}\.[0-9]{1,3}' | head -1)
if [[ x${ServiceAccount} == x ]]
then
    sa_name="sa-${TaskUUID}"
else
    sa_name="${ServiceAccount}"
fi

if [[ x${Namespace} == x ]]
then
    namespace="kube-system"
    first_namespace="default"
else
    namespace="${Namespace//,/ }"
    first_namespace=$(awk '{print $1}' <<<"$namespace")
fi

creat_never_expires_token(){
local namespace=$1
local sa_name=$2
if [[ ${KubeVersion} -lt 1.20 ]]
then
    kubectl get secret $(kubectl get sa ${sa_name} -n "${namespace}" -o jsonpath={.secrets[0].name}) -n "${namespace}" -o jsonpath={.data.token} | base64 -d
else
kubectl apply -f - >&2 << EOF
apiVersion: v1
kind: Secret
metadata:
  name: "token-${sa_name}"
  namespace: "${namespace}"
  annotations:
    kubernetes.io/service-account.name: "${sa_name}"
type: kubernetes.io/service-account-token
EOF
    kubectl get secret token-${sa_name} -n "${namespace}" -o jsonpath='{.data.token}' | base64 -d
fi
}

gen_token(){
    local namespace="$1"
    local sa_name=$2
    if [[ x"$ValidTime" != x ]]
    then
        KubeToken=$(kubectl create token -n $namespace  $sa_name  --duration=${ValidTime_h}h)
    else
        KubeToken=$(creat_never_expires_token)
    fi
}

creat_custom_role(){
local namespace="$1"
local roleName="$2"
if [[ x${CustomNamespacedRole} != x ]]
then
cat <<EOF | kubectl create -f -
apiVersion: rbac.authorization.k8s.io/v1
kind: Role
metadata:
  labels:
    app.kubernetes.io/managed-by: scripts
  name: ${roleName}
  namespace: "${namespace}"
$(cat ${CustomNamespacedRole})
EOF
fi
}

creat_custom_clusterRole(){
local roleName="$1"
if [[ x${CustomClusterRole} != x ]]
then
cat <<EOF | kubectl create -f -
apiVersion: rbac.authorization.k8s.io/v1
kind: ClusterRole
metadata:
  labels:
    app.kubernetes.io/managed-by: scripts
  name: ${roleName}
$(cat ${CustomClusterRole})
EOF
fi
}

cleanup() {
    # 必须在执行任何其他命令前先保存退出码，否则 $? 会被覆盖
    local exit_code=$?
    rm -rf "temp/${ClusterID}/${TaskUUID}" || echo
    # rm -rf data/kubeconfigs/${TaskUUID}_${ClusterID}.kubeconfig || echo 
    if [ $exit_code -ne 0 ]; then
        echo "检测到脚本执行失败（退出码: $exit_code），执行清理操作..."
        rm -rf ${KubeconfigOutput}
        kubectl delete serviceaccount ${sa_name} -n "${namespace}"

        if [[ x${CustomNamespacedRole} != x ]]
        then
            rm -rf ${CustomNamespacedRole}
            for ns in $namespace
            do
                kubectl delete Role "$KubeRoleName" -n "$ns" || echo
                kubectl delete RoleBinding "$KubeRoleName" -n "$ns" || echo
                sleep 0.1
            done
        fi
        if [[ x${CustomClusterRole} != x ]]
        then
            rm -rf ${CustomClusterRole}
            kubectl delete ClusterRole "$KubeRoleName" || echo
            kubectl delete ClusterRoleBinding "$KubeRoleName" || echo
        fi
        echo "清理完毕。"
    else
        echo "脚本执行成功，跳过清理。"
    fi
    
    # 以脚本原有的退出码退出，保留错误状态
    exit $exit_code
}




init_ansible(){
if [[ ${TYPE} == cert ]]
then
    if ! command -v ansible &>/dev/null
    then
        echo "任务依赖ansible工具。。。" >&2
        exit 1
    fi
fi
cat > ${tmp_cert_dir}/hosts <<EOF
[first_master]
$KubeMasterAddr
EOF
}


get_ca_to_local(){
    if [[ x$Privatekey != x ]]
    then
        chmod 600 $privatekey
        ansible-playbook -i ${tmp_cert_dir}/hosts -e ansible_user="appadmin" --private-key $privatekey -e tempCertDir="${tmp_cert_dir}"  -e kubeVersion="${KubeVersion}" -b sycn-master-ca-playbook.yaml
    fi
    if [[ x$Privatekey == x ]] && [[ x"${sshPass}" != x ]]
    then
        ansible-playbook -i ${tmp_cert_dir}/hosts  -e ansible_user="${sshUser}" -e  ansible_password="${sshPass}" -e tempCertDir="${tmp_cert_dir}"  -e kubeVersion="${KubeVersion}" -b sycn-master-ca-playbook.yaml
    fi
}


gen_cert(){
    local ca_dir=$1
    local validTimeDays=$ValidTime
    if [[ x"$ValidTime" == x ]]
    then
       local validTimeDays=35600
    fi


    # 生成私钥
    openssl genrsa -out ${ca_dir}/${sa_name}.key 2048

    # 生成 CSR（Common Name = 用户名，Organization = 用户组，可选）
    if [[ $Level == namespace ]]
    then
        openssl req -new -key ${ca_dir}/${sa_name}.key -out ${ca_dir}/${sa_name}.csr -subj "/CN=${sa_name}/O=namespaceAdmin"
    fi
    if [[ $Level == cluster ]]
    then
        openssl req -new -key ${ca_dir}/${sa_name}.key -out ${ca_dir}/${sa_name}.csr -subj "/CN=${sa_name}/O=clusterAdmin"
    fi
    openssl x509 -req -in ${ca_dir}/${sa_name}.csr -CA ${ca_dir}/ca.crt -CAkey ${ca_dir}/ca.key -CAcreateserial -out ${ca_dir}/${sa_name}.crt -days $validTimeDays
}

main_token(){
    # 创建sa
    kubectl create serviceaccount ${sa_name} -n "${first_namespace}"
    # 获取token
    gen_token "${first_namespace}" ${sa_name} 

    creat_custom_clusterRole "$KubeRoleName"
    if [[ x${CustomNamespacedRole} != x ]]
    then
        for ns in $namespace
        do
            creat_custom_role "${ns}" "$KubeRoleName"
            sleep 0.2
        done
    fi

    # 生成kubeconfig
    kubectl config set-cluster kubernetes --server="${KubeApiserver}" --insecure-skip-tls-verify=true --kubeconfig=${KubeconfigOutput}
    kubectl config set-credentials ${sa_name} --token="${KubeToken}" --kubeconfig=${KubeconfigOutput}
    kubectl config set current-context ${first_namespace} --kubeconfig=${KubeconfigOutput}
    kubectl config set contexts.${first_namespace}.namespace ${first_namespace} --kubeconfig=${KubeconfigOutput}


    if [[ $Level == cluster ]]
    then
        # 绑定集群权限
        if [[ x${CustomClusterRole} != x ]]
        then
            kubectl create clusterrolebinding "$KubeRoleName" --clusterrole="$KubeRoleName" --serviceaccount=${namespace}:${sa_name}
        else
            kubectl create clusterrolebinding "$KubeRoleName" --clusterrole=cluster-admin --serviceaccount=${namespace}:${sa_name}
        fi
        kubectl config set-context ${first_namespace} --cluster=kubernetes --namespace=${first_namespace} --user=${sa_name} --kubeconfig=${KubeconfigOutput}
    fi

    # ns级别配置
    if [[ $Level == namespace ]]
    then
        for ns in $namespace
        do
            if [[ x${CustomNamespacedRole} != x ]]
            then
                kubectl create rolebinding "$KubeRoleName" --role="$KubeRoleName" --serviceaccount=kube-system:${sa_name} --namespace="${ns}"
            elif [[ x${CustomClusterRole} != x ]] && [[ x${CustomNamespacedRole} == x ]]
            then
                kubectl create rolebinding "$KubeRoleName" --clusterrole="$KubeRoleName" --serviceaccount=kube-system:${sa_name} --namespace="${ns}"
            else
                kubectl create rolebinding "$KubeRoleName" --clusterrole=cluster-admin --serviceaccount=kube-system:${sa_name} --namespace="${ns}"
            fi
            kubectl config set-context "${ns}" --cluster=kubernetes --namespace="${ns}" --user=${sa_name} --kubeconfig=${KubeconfigOutput}
        done
    fi
}

main_cert(){
    tmp_cert_dir="temp/${ClusterID}/${TaskUUID}"
    privatekey="data/privatekeys/${Privatekey}"
    mkdir -p ${tmp_cert_dir} || echo
    init_ansible
    echo "初始化ansible失败" >> debug.log
    get_ca_to_local >> debug.log
    echo "获取master根证书失败" >> debug.log
    gen_cert ${tmp_cert_dir}
    echo "生成新证书失败" >> debug.log

    # 生成kubeconfig
    kubectl config set-cluster kubernetes --server="${KubeApiserver}" --insecure-skip-tls-verify=true  --kubeconfig=${KubeconfigOutput}
    kubectl config set-credentials ${sa_name} --client-certificate=${tmp_cert_dir}/${sa_name}.crt --client-key=${tmp_cert_dir}/${sa_name}.key --embed-certs=true --kubeconfig=${KubeconfigOutput}
    echo "生成kubeconfig失败" >> debug.log
    if [[ $Level == cluster ]]
    then
        # 绑定集群权限
        if [[ x${CustomClusterRole} != x ]]
        then
            kubectl create clusterrolebinding "$KubeRoleName" --clusterrole="$KubeRoleName" --user=${sa_name}
        else
            kubectl create clusterrolebinding "$KubeRoleName" --clusterrole=cluster-admin --user=${sa_name}
        fi
        kubectl config set-context "default" --cluster=kubernetes --user=${sa_name} --kubeconfig=${KubeconfigOutput}
    fi

    # ns级别配置
    if [[ $Level == namespace ]]
    then
        for ns in $namespace
        do
            if [[ x${CustomNamespacedRole} != x ]]
            then
                kubectl create rolebinding "$KubeRoleName" --role="$KubeRoleName" --user=${sa_name} --namespace="${ns}"
            elif [[ x${CustomClusterRole} != x ]] && [[ x${CustomNamespacedRole} == x ]]
            then
                kubectl create rolebinding "$KubeRoleName" --clusterrole="$KubeRoleName" --user=${sa_name} --namespace="${ns}"
            else
                kubectl create rolebinding "$KubeRoleName" --clusterrole=cluster-admin --user=${sa_name} --namespace="${ns}"
            fi
            kubectl config set-context "default" --cluster=kubernetes --user=${sa_name} --namespace="${ns}" --kubeconfig=${KubeconfigOutput}
        done
    fi
    echo "配置kubeconfig失败" >> debug.log
    kubectl config use-context default --kubeconfig=${KubeconfigOutput}
}






if [[ ${TYPE} == token ]]
then
    main_token
fi
if [[ ${TYPE} == cert ]]
then
    main_cert
fi

cat >> ${KubeconfigOutput} <<EOF
# Record variable settings BEGIN
# TYPE="$TYPE"
# ValidTime="$ValidTime"
# Cluster="$Cluster"
# ClusterID="${ClusterID}"
# Namespace="$Namespace"
# TaskUUID="$TaskUUID"
# CustomClusterRole="$CustomClusterRole"
# CustomNamespacedRole="$CustomNamespacedRole"
# Level="${Level}"
# ServiceAccount="${ServiceAccount}"
# KubeconfigOutput="${KubeconfigOutput}"
# Privatekey="${Privatekey}"
# Record variable settings END
EOF

# 注册陷阱，无论是正常退出还是报错退出，都会执行 cleanup
trap cleanup EXIT

# # namespace级别的设置
# if [[ $Level == namespace ]] && [[ x"$ValidTime" != x ]]
# then
# # TYPE为token的情况

# kubectl create token -n kube-system  daocloud  --duration=${ValidTime_h}h


# fi





# cat "${KUBECONFIG}"
