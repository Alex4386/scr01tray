// SCR01 Tray Companion: runs on the SCR01 and serves libscr01tray's companion over Wi‑Fi.
// The library is built here with the companion's tags, for the SCR01's ABI only.
plugins {
    id("com.android.application")
}

val scr01Version = scr01Version()

android {
    namespace = "me.alex4386.utils.scr01tray.companion"
    compileSdk = 36
    ndkVersion = "30.0.16248370"

    defaultConfig {
        applicationId = "me.alex4386.utils.scr01tray.companion"
        // The SCR01 runs Android 11.
        minSdk = 30
        targetSdk = 36
        versionName = scr01Version
        versionCode = versionCodeOf(scr01Version)
    }

    // One key for every release, or an update cannot install over the companion: the
    // release workflow passes it (SCR01_ANDROID_KEYSTORE). Without it, the debug key,
    // whose builds update only each other.
    val keystore = System.getenv("SCR01_ANDROID_KEYSTORE_FILE")
    signingConfigs {
        if (keystore != null) {
            create("release") {
                storeFile = file(keystore)
                storePassword = System.getenv("SCR01_ANDROID_KEYSTORE_PASS")
                keyAlias = "scr01tray"
                keyPassword = System.getenv("SCR01_ANDROID_KEYSTORE_PASS")
            }
        }
    }

    buildTypes {
        release {
            isMinifyEnabled = false
            signingConfig = signingConfigs.getByName(if (keystore != null) "release" else "debug")
        }
    }

    compileOptions {
        sourceCompatibility = JavaVersion.VERSION_17
        targetCompatibility = JavaVersion.VERSION_17
    }

    // Extracted onto the device, so libscr01pty.so is a file su can run.
    packaging {
        jniLibs.useLegacyPackaging = true
    }

    // F-Droid's repository takes this APK as built: no blob of Google's signing the dependencies.
    dependenciesInfo {
        includeInApk = false
        includeInBundle = false
    }
}

val libscr01tray = libscr01tray(
    tags = listOf("companion", "terminal", "root"),
    abis = listOf("arm64-v8a"),
    minSdk = 30,
    ndkDirectory = androidComponents.sdkComponents.ndkDirectory,
)
android.sourceSets.getByName("main").jniLibs.directories.add(libscr01tray.get().asFile.path)
// The root terminal helper, beside the library.
scr01pty(abis = listOf("arm64-v8a"), out = libscr01tray)

dependencies {
    implementation(project(":core"))
}
