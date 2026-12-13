// What the Android apps share: libscr01tray's JNI (Libscr01tray), typed calls (Scr01),
// the protobuf messages, generated at build time from the repository's proto/
// (src/main/proto links there), and text for readings. The library itself, with each
// app's build tags, comes from the app (buildSrc's libscr01tray).
plugins {
    id("com.android.library")
    id("com.google.protobuf")
}

android {
    namespace = "me.alex4386.utils.scr01tray.core"
    compileSdk = 36

    defaultConfig {
        minSdk = 24
    }

    compileOptions {
        sourceCompatibility = JavaVersion.VERSION_17
        targetCompatibility = JavaVersion.VERSION_17
    }
}

protobuf {
    protoc { artifact = "com.google.protobuf:protoc:4.36.2" }
    generateProtoTasks {
        all().forEach { task ->
            task.builtins { create("java") { option("lite") } }
        }
    }
}

dependencies {
    api("com.google.protobuf:protobuf-javalite:4.36.2")
}
