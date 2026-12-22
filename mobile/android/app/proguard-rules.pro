# Cove Android ProGuard / R8 rules.
# Note: isMinifyEnabled is currently false in app/build.gradle.kts.
# Keep these baseline rules in place so release builds stay safe if R8 shrinking is enabled later.

# Keep BuildConfig fields referenced via reflection or tooling.
-keep class dev.cove.mobile.BuildConfig { *; }

# kotlinx.serialization runtime & generated serializers
-keepattributes *Annotation*, InnerClasses
-dontnote kotlinx.serialization.AnnotationsKt
-keepclassmembers class kotlinx.serialization.json.** {
    *** Companion;
}
-keepclasseswithmembers class kotlinx.serialization.json.** {
    kotlinx.serialization.KSerializer serializer(...);
}
-keep,includedescriptorclasses class dev.cove.mobile.**$$serializer { *; }
-keepclassmembers class dev.cove.mobile.** {
    *** Companion;
}
-keepclasseswithmembers class dev.cove.mobile.** {
    kotlinx.serialization.KSerializer serializer(...);
}

# OkHttp optional platform/annotation classes
-dontwarn okhttp3.**
-dontwarn okio.**
-dontwarn javax.annotation.**
-dontwarn org.conscrypt.**
-dontwarn org.bouncycastle.**
-dontwarn org.openjsse.**
