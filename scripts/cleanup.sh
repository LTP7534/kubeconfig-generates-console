#!/bin/bash

set -euo pipefail

: "${KUBECONFIG:?KUBECONFIG 未设置}"
: "${TYPE:?TYPE 未设置}"
: "${Cluster:?Cluster 未设置}"
: "${KubeconfigOutput:?KubeconfigOutput 未设置}"

if [[ x"$ValidTime" != x ]]
then
    ValidTime_h=$((ValidTime * 24))
    ValidTime_m=$((ValidTime_h * 60))
    ValidTime_s=$((ValidTime_m * 60))
fi

KubeRoleName="role-${ClusterID//_/-}-${TaskUUID}"

if [[ x${ServiceAccount} == x ]]
then
    sa_name="sa-${TaskUUID}"
else
    sa_name="${ServiceAccount}"
fi


if [[ x${Namespace} == x ]]
then
    namespace="kube-system"
else
    namespace="${Namespace//,/ }"
fi

cleanup() {
        kubectl delete serviceaccount ${sa_name} -n "${namespace}" || echo

        kubectl delete secret token-${sa_name} -n "${namespace}" || echo

        if [[ x${CustomNamespacedRole} != x ]]
        then
            rm -rf ${CustomNamespacedRole}
            for ns in $namespace
            do
                kubectl delete Role "$KubeRoleName" -n $ns || echo
                kubectl delete RoleBinding "$KubeRoleName" -n "$ns" || echo
                sleep 0.2
            done
        fi
        if [[ x${CustomClusterRole} != x ]]
        then
            rm -rf ${CustomClusterRole}
            kubectl delete ClusterRole "$KubeRoleName" || echo
            kubectl delete ClusterRoleBinding "$KubeRoleName" || echo
        fi
        kubectl delete clusterrolebinding "$KubeRoleName" || echo
}

cleanup

