//go:build android && cgo

#include <jni.h>
#include <stdlib.h>
#include "_cgo_export.h"

JNIEXPORT jstring JNICALL Java_io_github_mouseshuo_linkflow_Core_start(JNIEnv *env, jclass unused, jstring path) {
    const char *p = (*env)->GetStringUTFChars(env, path, NULL);
    if (!p) return NULL;
    char *link = LinkFlowStart((char *)p);
    (*env)->ReleaseStringUTFChars(env, path, p);
    jstring result = (*env)->NewStringUTF(env, link);
    free(link);
    return result;
}
JNIEXPORT void JNICALL Java_io_github_mouseshuo_linkflow_Core_stop(JNIEnv *env, jclass unused) {
    LinkFlowStop();
}
JNIEXPORT void JNICALL Java_io_github_mouseshuo_linkflow_Core_networks(JNIEnv *env, jclass unused, jstring raw) {
    const char *p = (*env)->GetStringUTFChars(env, raw, NULL);
    if (!p) return;
    LinkFlowNetworks((char *)p);
    (*env)->ReleaseStringUTFChars(env, raw, p);
}
