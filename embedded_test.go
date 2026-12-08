package di

import (
	"reflect"
	"testing"

	"github.com/stretchr/testify/require"
)

type embeddedDependency struct{ _ int } // non-zero size gives each instance its own address

type embeddedRequestDependency struct {
	_ Scope `di.scope:"request"`
}

type EmbeddedBase struct {
	Dependency *embeddedDependency `di.inject:""`
}

type EmbeddedRequestBase struct {
	Request *embeddedRequestDependency `di.inject:"request"`
}

// An injection error inside an embedded struct must fail startup, exactly as
// it does for the bean's own fields, instead of leaving the field nil.
func TestEmbeddedInjectionErrorsFailInitialization(t *testing.T) {
	for _, test := range []struct {
		name     string
		beanType reflect.Type
		expected string
	}{
		{"missing dependency", reflect.TypeFor[*struct{ EmbeddedBase }](), "no candidates found for the injection"},
		{"request-scoped dependency", reflect.TypeFor[*struct{ EmbeddedRequestBase }](), requestScopedBeansCantBeInjected},
	} {
		t.Run(test.name, func(t *testing.T) {
			defer resetContainer()
			_, err := RegisterBean("request", reflect.TypeFor[*embeddedRequestDependency]())
			require.NoError(t, err)
			_, err = RegisterBean("bean", test.beanType)
			require.NoError(t, err)
			require.EqualError(t, InitializeContainer(), test.expected)
		})
	}
}

type embeddedUnexportedBase struct {
	Dependency *embeddedDependency `di.inject:""`
	dependency *embeddedDependency `di.inject:""`
}

// Embedding a struct of an unexported type makes the embedded field itself
// unexported. Injection must reach its fields instead of panicking in reflect.
func TestInjectionIntoEmbeddedStructOfUnexportedType(t *testing.T) {
	defer resetContainer()
	type bean struct{ embeddedUnexportedBase }
	_, err := RegisterBean("dependency", reflect.TypeFor[*embeddedDependency]())
	require.NoError(t, err)
	_, err = RegisterBean("bean", reflect.TypeFor[*bean]())
	require.NoError(t, err)
	require.NoError(t, InitializeContainer())
	instance := GetInstance("bean").(*bean)
	dependency := GetInstance("dependency")
	require.Same(t, dependency, instance.Dependency)
	require.Same(t, dependency, instance.dependency)
}
