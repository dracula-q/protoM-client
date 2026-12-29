import java.io.File
import java.util.Properties

plugins {
    id("com.android.application")
    id("org.jetbrains.kotlin.android")
    id("org.jetbrains.kotlin.plugin.compose")
}

val versionsFile = File(rootDir, "../scripts/versions.env")
val versions = Properties().apply {
    if (versionsFile.isFile) {
        versionsFile.inputStream().use { load(it) }
    }
}

fun reqVersion(key: String): String =
    versions.getProperty(key)?.trim() ?: error("Missing $key in scripts/versions.env")

val androidMinSdk = reqVersion("ANDROID_MIN_SDK").toInt()
val androidCompileSdk = reqVersion("ANDROID_COMPILE_SDK").toInt()
val androidTargetSdk = reqVersion("ANDROID_TARGET_SDK").toInt()
val androidNdkVersion = reqVersion("ANDROID_NDK_VERSION")
val composeBomVersion = reqVersion("COMPOSE_BOM_VERSION")

android {
    namespace = "dev.protom.client"
    compileSdk = androidCompileSdk
    ndkVersion = androidNdkVersion

    defaultConfig {
        applicationId = "dev.protom.client"
        minSdk = androidMinSdk
        targetSdk = androidTargetSdk
        versionCode = System.getenv("PROTOM_VERSION_CODE")?.trim()?.takeIf { it.isNotEmpty() }?.let { requireNotNull(it.toIntOrNull()?.takeIf { code -> code > 0 }) { "PROTOM_VERSION_CODE must be a positive integer" } } ?: 1
        versionName = System.getenv("PROTOM_VERSION_NAME")?.trim()?.takeIf { it.isNotEmpty() } ?: "1.0.0"

        ndk {
            abiFilters += listOf("arm64-v8a")
        }

        testInstrumentationRunner = "androidx.test.runner.AndroidJUnitRunner"
    }

    buildTypes {
        debug {
            isMinifyEnabled = false
        }
        release {
            isMinifyEnabled = false
            proguardFiles(
                getDefaultProguardFile("proguard-android-optimize.txt"),
                "proguard-rules.pro"
            )
        }
    }

    compileOptions {
        sourceCompatibility = JavaVersion.VERSION_17
        targetCompatibility = JavaVersion.VERSION_17
    }

    kotlinOptions {
        jvmTarget = "17"
    }

    buildFeatures {
        compose = true
        buildConfig = true
    }

    packaging {
        // Required for 16 KB page-size alignment compatibility on Android 15+ devices.
        jniLibs {
            useLegacyPackaging = false
        }
        resources {
            excludes += "/META-INF/{AL2.0,LGPL2.1}"
        }
    }

    testOptions {
        unitTests {
            isReturnDefaultValues = true
        }
    }

    lint {
        abortOnError = true
        warningsAsErrors = false
        disable += setOf("GradleDependency", "NewerVersionAvailable")
    }
}

dependencies {
    implementation(files("libs/protom.aar"))

    val composeBom = platform("androidx.compose:compose-bom:$composeBomVersion")
    implementation(composeBom)
    androidTestImplementation(composeBom)
    debugImplementation(composeBom)

    implementation("androidx.compose.ui:ui")
    implementation("androidx.compose.foundation:foundation")
    implementation("androidx.compose.material3:material3")
    implementation("androidx.compose.ui:ui-tooling-preview")

    implementation("androidx.activity:activity-compose:1.9.3")
    implementation("androidx.core:core-ktx:1.15.0")
    implementation("androidx.lifecycle:lifecycle-runtime-ktx:2.8.7")
    implementation("androidx.lifecycle:lifecycle-runtime-compose:2.8.7")
    implementation("androidx.lifecycle:lifecycle-viewmodel-compose:2.8.7")
    implementation("org.jetbrains.kotlinx:kotlinx-coroutines-android:1.9.0")

    testImplementation("junit:junit:4.13.2")
    testImplementation("org.jetbrains.kotlinx:kotlinx-coroutines-test:1.9.0")
    testImplementation("org.json:json:20240303")

    androidTestImplementation("androidx.compose.ui:ui-test-junit4")
    androidTestImplementation("androidx.test:core:1.7.0")
    androidTestImplementation("androidx.test.ext:junit:1.3.0")
    androidTestImplementation("androidx.test:runner:1.7.0")
    androidTestImplementation("androidx.test:rules:1.7.0")
    androidTestImplementation("androidx.test.espresso:espresso-core:3.7.0")
    androidTestImplementation("androidx.test.espresso:espresso-idling-resource:3.7.0")
    debugImplementation("androidx.compose.ui:ui-test-manifest")
}

configurations.configureEach {
    resolutionStrategy {
        force(
            "androidx.test.espresso:espresso-core:3.7.0",
            "androidx.test.espresso:espresso-idling-resource:3.7.0",
            "androidx.test:core:1.7.0",
            "androidx.test:runner:1.7.0",
            "androidx.test:monitor:1.8.0",
            "androidx.test:rules:1.7.0",
            "androidx.test.ext:junit:1.3.0",
        )
    }
}
